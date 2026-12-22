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

// rowRef names a saved message.
type rowRef struct {
	vdlm2 bool
	id    uint
}

// messageQueue holds the messages waiting for the workers. Saved messages that
// do not fit (and the backlog from the last run) wait in pending, by row ID.
type messageQueue struct {
	messages chan APMessageQeueueItem

	mu      sync.Mutex
	pending []rowRef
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

func newMessageQueue(size int) *messageQueue {
	if size <= 0 {
		size = defaultQueueSize
	}
	return &messageQueue{
		messages: make(chan APMessageQeueueItem, size),
		wake:     make(chan struct{}, 1),
		fed:      make(chan struct{}),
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
	saved := config.ACARSProcessorSettings.Database.Enabled
	switch {
	case saved && item.ACARSMessage.ID != 0:
		q.later(rowRef{id: item.ACARSMessage.ID})
	case saved && item.VDLM2Message.ID != 0:
		q.later(rowRef{vdlm2: true, id: item.VDLM2Message.ID})
	default:
		forget(item)
		log.Warn(Attention("the queue is full, dropped a message (%d dropped so far)", queueDrops.Add(1)))
	}
}

// forget deletes the row of a dropped message: it will never be processed, and
// unprocessed rows are not pruned.
func forget(item APMessageQeueueItem) {
	var err error
	switch {
	case item.ACARSMessage.ID != 0:
		err = db.Unscoped().Delete(&ACARSMessage{}, item.ACARSMessage.ID).Error
	case item.VDLM2Message.ID != 0:
		err = db.Unscoped().Delete(&VDLM2Message{}, item.VDLM2Message.ID).Error
	}
	if err != nil {
		log.Error(Attention("unable to delete a dropped message: %v", err))
	}
}

func (q *messageQueue) later(refs ...rowRef) {
	q.mu.Lock()
	q.pending = append(q.pending, refs...)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *messageQueue) next() (ref rowRef, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) == 0 {
		return ref, false
	}
	ref = q.pending[0]
	q.pending = q.pending[1:]
	return ref, true
}

// feed moves pending messages into the queue as there is room, until ctx is
// cancelled.
func (q *messageQueue) feed(ctx context.Context) {
	defer close(q.fed)
	for ctx.Err() == nil {
		ref, ok := q.next()
		if !ok {
			select {
			case <-ctx.Done():
			case <-q.wake:
			}
			continue
		}
		item, err := loadSaved(ref)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			log.Error(Attention("saved message %d is gone: %v", ref.id, err))
			continue
		}
		if err != nil {
			log.Error(Attention("unable to load saved message %d, trying again: %v", ref.id, err))
			// Behind the others, so one bad row does not hold them all.
			q.later(ref)
			select {
			case <-ctx.Done():
			case <-time.After(loadRetry):
			}
			continue
		}
		select {
		case <-ctx.Done():
		case q.messages <- item:
		}
	}
}

// loadSaved reads a saved message back as a queue item.
func loadSaved(ref rowRef) (item APMessageQeueueItem, err error) {
	if ref.vdlm2 {
		var v VDLM2Message
		if err := db.First(&v, ref.id).Error; err != nil {
			return item, err
		}
		if v.Kind == "" {
			// Rows from v2.0.3 do not say whether there was ACARS data.
			acars := v.VDL2.AVLC.ACARS
			v.HasACARS = acars.Label != "" || acars.MessageText != "" || acars.Registration != ""
			v.derive()
		}
		// Prepare() fills calculated fields
		return APMessageQeueueItem{VDLM2Message: v, APMessage: v.Prepare()}, nil
	}
	var a ACARSMessage
	if err := db.First(&a, ref.id).Error; err != nil {
		return item, err
	}
	if a.Kind == "" {
		a.derive()
	}
	return APMessageQeueueItem{ACARSMessage: a, APMessage: a.Prepare()}, nil
}

// backlog lists the saved messages that were never processed.
func backlog() (refs []rowRef, err error) {
	for _, table := range []struct {
		model any
		vdlm2 bool
	}{{&ACARSMessage{}, false}, {&VDLM2Message{}, true}} {
		var ids []uint
		if err := db.Model(table.model).Where("processed = ?", false).Order("id").Pluck("id", &ids).Error; err != nil {
			return nil, err
		}
		for _, id := range ids {
			refs = append(refs, rowRef{vdlm2: table.vdlm2, id: id})
		}
	}
	return refs, nil
}
