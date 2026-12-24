package app

import (
	"context"
	"errors"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

// The wait after a saved message could not be loaded.
const loadRetry = 5 * time.Second

// Messages dropped because the queue was full and there was no database.
var QueueDrops atomic.Uint64

// MessageQueue holds the messages waiting for the workers. Saved messages that
// do not fit (and the backlog from the last run) wait in pending, by row ID.
type MessageQueue struct {
	Messages chan core.APMessageQeueueItem
	// What the modules remember, until shutdown.
	State *core.Store
	// The connections already said to send messages that get no tag.
	untagged sync.Map
	// Blocks waiting for a longer copy.
	Hold LongestHold
	// Every line a source receives is kept here first, nil to keep none.
	Lines *Lines

	mu      sync.Mutex
	pending []pendingRow
	wake    chan struct{}
	// Closed when feed returns.
	Fed chan struct{}
	// Closed when the program is asked to stop.
	Stopping <-chan struct{}
	// The sources, the feeder, the workers and the pruner.
	Running sync.WaitGroup
	// closed, once the database is, under gate.
	gate   sync.RWMutex
	closed bool
	// The one the run saves its messages in.
	database *core.Database
	// Set when the run starts, if what is not handled waits in the database.
	saves bool
	// Stopped is how the stop went, set by Shutdown.
	Stopped Stopped
	// How many messages Save has taken, and whether one of the sources is making
	// room in a database in memory, and has said so.
	taken             atomic.Uint64
	bounding, trimmed atomic.Bool
}

// pendingRow is a saved message waiting for room, with its item's since.
type pendingRow struct {
	core.RowRef
	since time.Time
}

func NewMessageQueue(size int) *MessageQueue {
	if size <= 0 {
		size = core.DefaultQueueSize
	}
	return &MessageQueue{
		Messages: make(chan core.APMessageQeueueItem, size),
		wake:     make(chan struct{}, 1),
		Fed:      make(chan struct{}),
		State:    core.NewStore(),
		database: core.OpenedDatabase(),
	}
}

// AddWait queues a message once there is room. It is for input that can be
// read at any pace, such as a file on standard input. A stop ends the wait; a
// saved message is then picked up at the next start.
func (q *MessageQueue) AddWait(item core.APMessageQeueueItem) {
	select {
	case q.Messages <- item:
	case <-q.Stopping:
	}
}

// Add queues a newly received message without ever blocking the reader.
func (q *MessageQueue) Add(item core.APMessageQeueueItem) {
	select {
	case q.Messages <- item:
		return
	default:
	}
	// A database in memory is history for the similarity filter, not a place to
	// wait: without an enabled one the message is dropped.
	ref := item.Message.Row().Ref
	if core.Settings.Database.Enabled && ref.ID != 0 {
		q.Wait(pendingRow{ref, item.Since})
		return
	}
	forget(item.Message)
	log.Warn(core.Attention("the queue is full, dropped a message (%d dropped so far)", QueueDrops.Add(1)))
}

// forget deletes the row of a dropped message: it will never be processed, and
// unprocessed rows are not pruned.
func forget(message core.Message) {
	if message.Row().Ref.ID == 0 {
		return
	}
	if err := core.DB.Unscoped().Delete(message).Error; err != nil {
		log.Error(core.Attention("unable to delete a dropped message: %v", err))
	}
}

// Later queues messages left over from the last run.
func (q *MessageQueue) Later(refs ...core.RowRef) {
	for _, ref := range refs {
		q.Wait(pendingRow{RowRef: ref})
	}
}

func (q *MessageQueue) Wait(row pendingRow) {
	q.mu.Lock()
	q.pending = append(q.pending, row)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// depth is how many messages wait for a worker.
func (q *MessageQueue) depth() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.Messages) + len(q.pending)
}

// unsaved is how many messages wait for a worker with no database to keep them
// for the next run, so that a stop drops them.
func (q *MessageQueue) unsaved() int {
	if q.saves {
		return 0
	}
	return q.depth()
}

func (q *MessageQueue) Next() (row pendingRow, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) == 0 {
		return row, false
	}
	row = q.pending[0]
	q.pending = q.pending[1:]
	return row, true
}

// Feed moves pending messages into the queue as there is room, until ctx is
// cancelled.
func (q *MessageQueue) Feed(ctx context.Context) {
	defer close(q.Fed)
	for ctx.Err() == nil {
		row, ok := q.Next()
		if !ok {
			select {
			case <-ctx.Done():
			case <-q.wake:
			}
			continue
		}
		ref := row.RowRef
		item, err := loadFrom(q.database, ref)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			log.Error(core.Attention("saved message %d is gone: %v", ref.ID, err))
			continue
		}
		if errors.Is(err, errPanicked) {
			continue
		}
		if err != nil {
			log.Error(core.Attention("unable to load saved message %d, trying again: %v", ref.ID, err))
			// Behind the others, so one bad row does not hold them all.
			q.Wait(row)
			select {
			case <-ctx.Done():
			case <-time.After(loadRetry):
			}
			continue
		}
		item.Since = row.since
		select {
		case <-ctx.Done():
		case q.Messages <- item:
		}
	}
}

// errPanicked is why a saved message is not loaded when reading it panics.
var errPanicked = errors.New("reading the message panicked")

// LoadSaved is loadFrom for the database that is open, for the packages that
// test this one.
func LoadSaved(ref core.RowRef) (core.APMessageQeueueItem, error) {
	return loadFrom(core.OpenedDatabase(), ref)
}

// loadFrom reads a saved message back as a queue item. One that panics is marked
// as processed, or it would end the program at every start.
func loadFrom(from *core.Database, ref core.RowRef) (item core.APMessageQeueueItem, err error) {
	message := ref.Empty()
	if err := from.DB.First(message, ref.ID).Error; err != nil {
		return item, err
	}
	defer func() {
		if r := recover(); r != nil {
			Panics.Add(1)
			log.Error(core.Attention("panic while reading saved message %d, skipping it: %v\n%s", ref.ID, r, debug.Stack()))
			MarkProcessed(core.APMessageQeueueItem{Message: message, SavedIn: from})
			err = errPanicked
		}
	}()
	message.Restore()
	// newItem fills calculated fields
	item = core.NewItem(message)
	item.SavedIn = from
	if line := *message.Row().Raw; line != "" {
		item.Raw = []byte(line)
	}
	return item, nil
}

// Backlog lists the saved messages that were never processed.
func Backlog() (refs []core.RowRef, err error) {
	for _, vdlm2 := range []bool{false, true} {
		var ids []uint
		model := core.RowRef{VDLM2: vdlm2}.Empty()
		if err := core.DB.Model(model).Where("processed = ?", false).Order("id").Pluck("id", &ids).Error; err != nil {
			return nil, err
		}
		for _, id := range ids {
			refs = append(refs, core.RowRef{VDLM2: vdlm2, ID: id})
		}
	}
	return refs, nil
}
