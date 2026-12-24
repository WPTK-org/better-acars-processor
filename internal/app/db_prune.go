package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

const (
	// Most rows deleted at once, so that other work is not kept waiting.
	PruneBatch = 500
	pruneEvery = time.Hour
	// How many messages are taken between two looks at a database in memory.
	historyEvery = 256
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

// boundMemory keeps a database in memory within what the program has for it: the
// messages that no filter looks back at go when the database is off, and the
// oldest go when it fills up all the same. Only one source does it at a time.
func (q *MessageQueue) boundMemory() {
	if !q.bounding.CompareAndSwap(false, true) {
		return
	}
	defer q.bounding.Store(false)
	var err error
	if !core.Settings.Database.Enabled {
		err = pruneHistory()
	}
	trimmed, trimErr := trimMemory()
	if err := errors.Join(err, trimErr); err != nil {
		log.Error(core.Attention("unable to make room in the database in memory: %v", err))
	}
	if trimmed && q.trimmed.CompareAndSwap(false, true) {
		log.Warn(core.Attention("the database in memory is nearly full, so its oldest messages and positions are deleted early: the similarity filter, the digest and the tracks see fewer of them. A database file has no such limit"))
	}
}

// oldestKept is the ID of the last processed row of model that the similarity
// filters look back at, 0 while there are not that many. Rows below it may go.
func oldestKept(db *gorm.DB, model any, keep int) (uint, error) {
	var ids []uint
	err := db.Model(model).Where("processed = ?", true).Order("id DESC").Offset(keep-1).Limit(1).Pluck("id", &ids).Error
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	return ids[0], nil
}

// pruneHistory deletes the processed messages the filters can no longer look
// back at, of a disabled database. Only the similarity filter reads the history,
// and no further than similarityHistory rows of each kind.
func pruneHistory() error {
	for _, model := range Models {
		before, err := oldestKept(core.DB, model, similarityHistory())
		if err != nil {
			return err
		}
		if err := core.DB.Unscoped().Where("processed = ? AND id < ?", true, before).Delete(model).Error; err != nil {
			return err
		}
	}
	return nil
}

// trimMemory deletes the oldest tenth of the processed messages of each kind, and
// of the positions, until a database in memory is no more than three quarters
// full or has none left. It reports whether it deleted any.
func trimMemory() (trimmed bool, err error) {
	type rows struct {
		model            any
		deletable, order string
	}
	tables := []rows{{&core.ACARSMessage{}, "processed = 1", "id"}, {&core.VDLM2Message{}, "processed = 1", "id"}}
	if core.Settings.HTTPServer.Tracks {
		tables = append(tables, rows{&TrackPoint{}, "1 = 1", "at"})
	}
	for {
		var pages, free, most int64
		for pragma, into := range map[string]*int64{"page_count": &pages, "freelist_count": &free, "max_page_count": &most} {
			if err := core.DB.Raw("PRAGMA " + pragma).Scan(into).Error; err != nil {
				return trimmed, err
			}
		}
		if pages-free <= most/4*3 {
			return trimmed, nil
		}
		deleted := int64(0)
		for _, table := range tables {
			var n int64
			if err := core.DB.Model(table.model).Where(table.deletable).Count(&n).Error; err != nil {
				return trimmed, err
			}
			if n == 0 {
				continue
			}
			// The last of the oldest tenth, so one row at least.
			var last int64
			if err := core.DB.Model(table.model).Where(table.deletable).Order(table.order).Offset(int((n-1)/10)).Limit(1).Pluck(table.order, &last).Error; err != nil {
				return trimmed, err
			}
			result := core.DB.Unscoped().Where(table.deletable).Where(table.order+" <= ?", last).Delete(table.model)
			if result.Error != nil {
				return trimmed, result.Error
			}
			deleted += result.RowsAffected
		}
		if deleted == 0 {
			return trimmed, nil
		}
		trimmed = true
	}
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
	// One for all of it: what is read from it must not be deleted from another, if
	// this outlives its run.
	db := core.DB
	var deleted int64
	for _, model := range Models {
		var before uint
		if keep > 0 {
			var err error
			if before, err = oldestKept(db, model, keep); err != nil {
				return err
			}
			if before == 0 {
				continue
			}
		}
		for ctx.Err() == nil {
			query := db.Unscoped().Model(model).Where("processed = ? AND created_at < ?", true, cutoff)
			if keep > 0 {
				query = query.Where("id < ?", before)
			}
			var ids []uint
			if err := query.Order("created_at").Limit(PruneBatch).Pluck("id", &ids).Error; err != nil {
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
	// Also once Tracks is off again.
	if db.Migrator().HasTable(&TrackPoint{}) {
		for ctx.Err() == nil {
			var ids []uint
			if err := db.Model(&TrackPoint{}).Where("at < ?", cutoff.UnixMilli()).Order("at").Limit(PruneBatch).Pluck("id", &ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				break
			}
			if err := db.Delete(&TrackPoint{}, ids).Error; err != nil {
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
