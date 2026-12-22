package app

import (
	"context"
	"fmt"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	log "github.com/sirupsen/logrus"
)

const (
	// Most rows deleted at once, so that other work is not kept waiting.
	PruneBatch = 500
	pruneEvery = time.Hour
)

// Most free pages given back at once, for the same reason.
var VacuumPages = 1000

// RetentionDays is how long processed rows are kept, 0 for ever. A database in
// memory is only history for the similarity filter; what is on disk is the
// user's, and is only deleted when asked for.
func RetentionDays() int {
	return core.KeptDays(core.Settings.Database)
}

// similarityHistory is how many processed rows the similarity filters look back
// at, the most of any step.
func similarityHistory() (rows int) {
	for _, step := range config.Active.Steps {
		similar := step.Filter.Builtin.PreviousMessageSimilarity
		if similar.Similarity == 0 {
			continue
		}
		lookBehind := similar.MaximumLookBehind
		if lookBehind <= 0 {
			lookBehind = filters.DefaultMaxLookbehind
		}
		rows = max(rows, lookBehind)
	}
	return rows
}

// pruneLoop prunes now and then every hour until ctx is cancelled.
func pruneLoop(ctx context.Context) {
	if RetentionDays() == 0 {
		return
	}
	tick := time.NewTicker(pruneEvery)
	defer tick.Stop()
	for ctx.Err() == nil {
		if err := PruneDatabase(ctx); err != nil {
			log.Error(core.Attention("unable to delete old messages: %v", err))
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// PruneDatabase deletes processed rows older than the retention time.
func PruneDatabase(ctx context.Context) error {
	days := RetentionDays()
	if days == 0 {
		return nil
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	keep := similarityHistory()
	var deleted int64
	for _, model := range Models {
		// Rows below this ID may go.
		var before []uint
		if keep > 0 {
			err := core.DB.Model(model).Where("processed = ?", true).
				Order("id DESC").Offset(keep-1).Limit(1).Pluck("id", &before).Error
			if err != nil {
				return err
			}
			if len(before) == 0 {
				continue
			}
		}
		for ctx.Err() == nil {
			query := core.DB.Unscoped().Model(model).Where("processed = ? AND created_at < ?", true, cutoff)
			if keep > 0 {
				query = query.Where("id < ?", before[0])
			}
			var ids []uint
			if err := query.Order("created_at").Limit(PruneBatch).Pluck("id", &ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				break
			}
			result := core.DB.Unscoped().Delete(model, ids)
			if result.Error != nil {
				return result.Error
			}
			deleted += result.RowsAffected
		}
	}
	// Also once Tracks is off again.
	if core.DB.Migrator().HasTable(&TrackPoint{}) {
		for ctx.Err() == nil {
			var ids []uint
			if err := core.DB.Model(&TrackPoint{}).Where("at < ?", cutoff.UnixMilli()).Order("at").Limit(PruneBatch).Pluck("id", &ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				break
			}
			if err := core.DB.Delete(&TrackPoint{}, ids).Error; err != nil {
				return err
			}
		}
	}
	if deleted > 0 {
		log.Info(core.Content("Deleted %d messages older than %d days", deleted, days))
	}
	// Also when nothing was deleted: a stop may have left pages from the last
	// run.
	if core.DB.Name() == "sqlite" {
		if err := giveSpaceBack(ctx); err != nil {
			return fmt.Errorf("unable to give space back: %w", err)
		}
	}
	return nil
}

// giveSpaceBack shrinks the file by its free pages, vacuumPages at a time,
// until none are left or ctx is cancelled.
func giveSpaceBack(ctx context.Context) error {
	// Without incremental auto_vacuum the free pages stay.
	mode, err := autoVacuum()
	if err != nil || mode != incrementalVacuum {
		return err
	}
	for ctx.Err() == nil {
		var free int
		if err := core.DB.Raw("PRAGMA freelist_count").Scan(&free).Error; err != nil || free == 0 {
			return err
		}
		if err := core.DB.Exec(fmt.Sprintf("PRAGMA incremental_vacuum(%d)", VacuumPages)).Error; err != nil {
			return err
		}
	}
	return nil
}
