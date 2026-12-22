package main

import (
	"context"
	"fmt"
	"time"

	log "github.com/sirupsen/logrus"
)

const (
	// Most rows deleted at once, so that other work is not kept waiting.
	pruneBatch = 500
	pruneEvery = time.Hour
)

// retentionDays is how long processed rows are kept, 0 for ever. A database in
// memory is only history for the similarity filter; what is on disk is the
// user's, and is only deleted when asked for.
func retentionDays() int {
	c := config.ACARSProcessorSettings.Database
	if c.RetentionDays > 0 {
		return c.RetentionDays
	}
	inMemory := c.Type != "mariadb" && c.Type != "mysql" && c.SQLiteDatabasePath == ":memory:"
	if !c.Enabled || inMemory {
		return 1
	}
	return 0
}

// similarityHistory is how many processed rows the similarity filters look back
// at, the most of any step.
func similarityHistory() (rows int) {
	for _, step := range config.Steps {
		similar := step.Filter.Builtin.PreviousMessageSimilarity
		if similar.Similarity == 0 {
			continue
		}
		lookBehind := similar.MaximumLookBehind
		if lookBehind <= 0 {
			lookBehind = defaultMaxLookbehind
		}
		rows = max(rows, lookBehind)
	}
	return rows
}

// pruneLoop prunes now and then every hour until ctx is cancelled.
func pruneLoop(ctx context.Context) {
	if retentionDays() == 0 {
		return
	}
	tick := time.NewTicker(pruneEvery)
	defer tick.Stop()
	for ctx.Err() == nil {
		if err := pruneDatabase(ctx); err != nil {
			log.Error(Attention("unable to delete old messages: %v", err))
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// pruneDatabase deletes processed rows older than the retention time.
func pruneDatabase(ctx context.Context) error {
	days := retentionDays()
	if days == 0 {
		return nil
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	keep := similarityHistory()
	var deleted int64
	for _, model := range models {
		// Rows below this ID may go.
		var before []uint
		if keep > 0 {
			err := db.Model(model).Where("processed = ?", true).
				Order("id DESC").Offset(keep-1).Limit(1).Pluck("id", &before).Error
			if err != nil {
				return err
			}
			if len(before) == 0 {
				continue
			}
		}
		for ctx.Err() == nil {
			query := db.Unscoped().Model(model).Where("processed = ? AND created_at < ?", true, cutoff)
			if keep > 0 {
				query = query.Where("id < ?", before[0])
			}
			var ids []uint
			if err := query.Order("created_at").Limit(pruneBatch).Pluck("id", &ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				break
			}
			result := db.Unscoped().Delete(model, ids)
			if result.Error != nil {
				return result.Error
			}
			deleted += result.RowsAffected
		}
	}
	if deleted == 0 {
		return nil
	}
	log.Info(Content("Deleted %d messages older than %d days", deleted, days))
	if db.Name() == "sqlite" {
		if err := db.Exec("PRAGMA incremental_vacuum").Error; err != nil {
			return fmt.Errorf("unable to give space back: %w", err)
		}
	}
	return nil
}
