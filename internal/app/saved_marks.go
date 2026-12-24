package app

import (
	"context"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

// savedMark is what processing changes of a saved message's row. What was
// received is never written again.
type savedMark struct {
	started, finished *time.Time
	processed         bool
	attempts          int
	sentTo            string
}

// write changes a row that is not processed yet: nothing makes one wait again.
func (m savedMark) write(db *gorm.DB, ref core.RowRef) error {
	return db.Model(ref.Empty()).Where("id = ? AND processed = ?", ref.ID, false).Updates(map[string]any{
		"processing_started_at":  m.started,
		"processing_finished_at": m.finished,
		"processed":              m.processed,
		"send_attempts":          m.attempts,
		"sent_to":                m.sentTo,
	}).Error
}

// unwritten are the marks that a database which was full or away did not take.
// Without them, messages that were sent would be sent again at the next start,
// however late that is.
var unwritten = struct {
	sync.Mutex
	// The database of the run, or of the last one while there is none. All the marks
	// are for its rows: in another, the numbers are those of other messages.
	into  *core.Database
	marks map[core.RowRef]savedMark
}{marks: map[core.RowRef]savedMark{}}

// takeUnwritten makes db the database that marks are written to. Those left from
// the run before are written if it is the same one, and dropped if it is not.
func takeUnwritten(db *core.Database) {
	unwritten.Lock()
	if n := len(unwritten.marks); n > 0 && !unwritten.into.Same(db) {
		if unwritten.into.Name != "" {
			log.Warn(core.Attention("another database is used now, so %d handled messages of the one before are not marked so, and are handled again when it is used", n))
		}
		clear(unwritten.marks)
	}
	unwritten.into = db
	unwritten.Unlock()
	// Said when it first failed.
	_, _ = writeUnwritten()
}

// handled tells whether a mark that is not written yet says that ref is done.
func handled(ref core.RowRef) bool {
	unwritten.Lock()
	defer unwritten.Unlock()
	return unwritten.marks[ref].processed
}

// updateSaved writes the marks of a saved message, or keeps them for
// writeUnwritten. A worker may outlive its run: it still writes to the database
// that has the message.
func updateSaved(item core.APMessageQeueueItem) {
	row := item.Message.Row()
	mark := savedMark{*row.Started, *row.Finished, *row.Processed, *row.SendAttempts, *row.SentTo}
	err := mark.write(item.SavedIn.DB, row.Ref)
	unwritten.Lock()
	defer unwritten.Unlock()
	if !unwritten.into.Same(item.SavedIn) {
		if err != nil {
			log.Error(core.Attention("unable to update a saved message, whose database is not used any more: %v", err))
		}
		return
	}
	databaseWrote(err)
	if err == nil {
		delete(unwritten.marks, row.Ref)
		return
	}
	DatabaseFailures.Add(1)
	log.Error(core.Attention("unable to update a saved message, trying again: %v", err))
	unwritten.marks[row.Ref] = mark
}

// writeUnwritten tries again to write the marks that failed, until one does. It
// returns how many are left. The lock is not held while the database is asked,
// which may take a minute.
func writeUnwritten() (left int, err error) {
	unwritten.Lock()
	defer unwritten.Unlock()
	written := 0
	for ref, mark := range unwritten.marks {
		into := unwritten.into
		unwritten.Unlock()
		err = mark.write(into.DB, ref)
		unwritten.Lock()
		if into != unwritten.into {
			// Another run has taken them.
			break
		}
		databaseWrote(err)
		if err != nil {
			break
		}
		if unwritten.marks[ref] == mark {
			delete(unwritten.marks, ref)
		}
		written++
	}
	if written > 0 {
		log.Info(core.Content("updated %d saved messages that the database did not take before", written))
	}
	return len(unwritten.marks), err
}

// retryUnwritten is writeUnwritten every loadRetry, until ctx is done.
func retryUnwritten(ctx context.Context) {
	tick := time.NewTicker(loadRetry)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			// Said when it first failed.
			_, _ = writeUnwritten()
		}
	}
}
