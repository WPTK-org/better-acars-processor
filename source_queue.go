package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

const defaultQueueSize = 1000

// The wait after a saved message could not be loaded.
const loadRetry = 5 * time.Second

// Messages dropped because the queue was full and there was no database.
var queueDrops atomic.Uint64

// messageQueue holds the messages waiting for the workers. Saved messages that
// do not fit (and the backlog from the last run) wait in pending, by row ID.
type messageQueue struct {
	messages chan APMessageQeueueItem
	// What the modules remember, until shutdown.
	state *store
	// The connections already said to send messages that get no tag.
	untagged sync.Map
	// Blocks waiting for a longer copy.
	hold longestHold

	mu      sync.Mutex
	pending []pendingRow
	wake    chan struct{}
	// Closed when feed returns.
	fed chan struct{}
	// Closed when the program is asked to stop.
	stopping <-chan struct{}
	// The sources, the feeder, the workers and the pruner.
	running sync.WaitGroup
	// closed, once the database is, under gate.
	gate   sync.RWMutex
	closed bool
}

// pendingRow is a saved message waiting for room, with its item's since.
type pendingRow struct {
	rowRef
	since time.Time
}

func newMessageQueue(size int) *messageQueue {
	if size <= 0 {
		size = defaultQueueSize
	}
	return &messageQueue{
		messages: make(chan APMessageQeueueItem, size),
		wake:     make(chan struct{}, 1),
		fed:      make(chan struct{}),
		state:    newStore(),
	}
}

// addWait queues a message once there is room. It is for input that can be
// read at any pace, such as a file on standard input. A stop ends the wait; a
// saved message is then picked up at the next start.
func (q *messageQueue) addWait(item APMessageQeueueItem) {
	select {
	case q.messages <- item:
	case <-q.stopping:
	}
}

// add queues a newly received message without ever blocking the reader.
func (q *messageQueue) add(item APMessageQeueueItem) {
	select {
	case q.messages <- item:
		return
	default:
	}
	// A database in memory is history for the similarity filter, not a place to
	// wait: without an enabled one the message is dropped.
	ref := item.Message.row().ref
	if config.ACARSProcessorSettings.Database.Enabled && ref.id != 0 {
		q.wait(pendingRow{ref, item.since})
		return
	}
	forget(item.Message)
	log.Warn(Attention("the queue is full, dropped a message (%d dropped so far)", queueDrops.Add(1)))
}

// forget deletes the row of a dropped message: it will never be processed, and
// unprocessed rows are not pruned.
func forget(message Message) {
	if message.row().ref.id == 0 {
		return
	}
	if err := db.Unscoped().Delete(message).Error; err != nil {
		log.Error(Attention("unable to delete a dropped message: %v", err))
	}
}

// later queues messages left over from the last run.
func (q *messageQueue) later(refs ...rowRef) {
	for _, ref := range refs {
		q.wait(pendingRow{rowRef: ref})
	}
}

func (q *messageQueue) wait(row pendingRow) {
	q.mu.Lock()
	q.pending = append(q.pending, row)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// depth is how many messages wait for a worker.
func (q *messageQueue) depth() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.messages) + len(q.pending)
}

func (q *messageQueue) next() (row pendingRow, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) == 0 {
		return row, false
	}
	row = q.pending[0]
	q.pending = q.pending[1:]
	return row, true
}

// feed moves pending messages into the queue as there is room, until ctx is
// cancelled.
func (q *messageQueue) feed(ctx context.Context) {
	defer close(q.fed)
	for ctx.Err() == nil {
		row, ok := q.next()
		if !ok {
			select {
			case <-ctx.Done():
			case <-q.wake:
			}
			continue
		}
		ref := row.rowRef
		item, err := loadSaved(ref)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			log.Error(Attention("saved message %d is gone: %v", ref.id, err))
			continue
		}
		if err != nil {
			log.Error(Attention("unable to load saved message %d, trying again: %v", ref.id, err))
			// Behind the others, so one bad row does not hold them all.
			q.wait(row)
			select {
			case <-ctx.Done():
			case <-time.After(loadRetry):
			}
			continue
		}
		item.since = row.since
		select {
		case <-ctx.Done():
		case q.messages <- item:
		}
	}
}

// loadSaved reads a saved message back as a queue item.
func loadSaved(ref rowRef) (item APMessageQeueueItem, err error) {
	message := ref.empty()
	if err := db.First(message, ref.id).Error; err != nil {
		return item, err
	}
	message.restore()
	// newItem fills calculated fields
	item = newItem(message)
	if line := *message.row().raw; line != "" {
		item.Raw = []byte(line)
	}
	return item, nil
}

// backlog lists the saved messages that were never processed.
func backlog() (refs []rowRef, err error) {
	for _, vdlm2 := range []bool{false, true} {
		var ids []uint
		model := rowRef{vdlm2: vdlm2}.empty()
		if err := db.Model(model).Where("processed = ?", false).Order("id").Pluck("id", &ids).Error; err != nil {
			return nil, err
		}
		for _, id := range ids {
			refs = append(refs, rowRef{vdlm2: vdlm2, id: id})
		}
	}
	return refs, nil
}
