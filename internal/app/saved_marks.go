package app

import (
	"context"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// savedMark is what processing changes of a saved message's row. What was
// received is never written again.
type savedMark struct {
	started, finished *time.Time
	processed         bool
	attempts          int
}

func (m savedMark) write(ref core.RowRef) error {
	err := core.DB.Model(ref.Empty()).Where("id = ?", ref.ID).Updates(map[string]any{
		"processing_started_at":  m.started,
		"processing_finished_at": m.finished,
		"processed":              m.processed,
		"send_attempts":          m.attempts,
	}).Error
	databaseWrote(err)
	return err
}

// unwritten are the marks that a database which was full or away did not take.
// Without them, messages that were sent would be sent again at the next start,
// however late that is.
var unwritten = struct {
	sync.Mutex
	marks map[core.RowRef]savedMark
}{marks: map[core.RowRef]savedMark{}}

// forgetUnwritten drops the marks of the run before, whose rows may be of another
// database.
func forgetUnwritten() {
	unwritten.Lock()
	defer unwritten.Unlock()
	clear(unwritten.marks)
}

// updateSaved writes the marks of a saved message, or keeps them for writeUnwritten.
func updateSaved(message core.Message) {
	row := message.Row()
	mark := savedMark{*row.Started, *row.Finished, *row.Processed, *row.SendAttempts}
	err := mark.write(row.Ref)
	unwritten.Lock()
	defer unwritten.Unlock()
	if err == nil {
		delete(unwritten.marks, row.Ref)
		return
	}
	DatabaseFailures.Add(1)
	log.Error(core.Attention("unable to update a saved message, trying again: %v", err))
	unwritten.marks[row.Ref] = mark
}

// writeUnwritten tries again to write the marks that failed, until one does. It
// returns how many are left.
func writeUnwritten() (left int, err error) {
	unwritten.Lock()
	defer unwritten.Unlock()
	written := 0
	for ref, mark := range unwritten.marks {
		if err = mark.write(ref); err != nil {
			break
		}
		delete(unwritten.marks, ref)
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
