package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync/atomic"
	"time"

	log "github.com/sirupsen/logrus"
)

// PublicationDelay holds a receiver's messages back before they are sent. A
// send that fails in a way worth trying again is queued again behind the others
// and is due after Delay once more, maxSendStarts tries in all. That is in
// memory only: nothing of it is left for the next start.
type PublicationDelay struct {
	// How long to hold each message before it is sent to this receiver, such as 30s or 5m. Held messages are kept in memory: those still waiting when the program stops are not sent.
	Delay string `json:",omitempty" jsonschema:"example=5m,default=0s" default:"0s"`
}

// delay is the time Delay asks for, 0 if unset.
func (p PublicationDelay) delay() (time.Duration, error) {
	if p.Delay == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(p.Delay)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%q is not a duration such as 30s or 5m", p.Delay)
	}
	return d, nil
}

// Most messages a delayed receiver holds. Tests lower it.
// shortcut: held in memory, lost at a stop and the same bound for every
// receiver; keep them in the database if that matters.
var delayQueueSize = 5000

// delayKey is the delayed receiver a queue belongs to.
type delayKey struct {
	step  int
	block string
}

type delayedSend struct {
	due time.Time
	// The delay it was held for, and how often sending it has failed.
	wait  time.Duration
	tries int
	// send ends its waits when stop is closed.
	send func(stop <-chan struct{}) error
}

// delayQueue sends one receiver's messages in the order they came, each once
// it is due. The delay of a receiver is constant, so that order is also the
// order they are due in.
type delayQueue struct {
	name    string
	waiting chan delayedSend
	// Done once the queue is told to stop.
	ctx  context.Context
	halt context.CancelFunc
	// Set while run holds a message that has not been sent.
	holding atomic.Bool
	// Closed when run returns.
	done    chan struct{}
	dropped int
}

func newDelayQueue(name string) *delayQueue {
	q := &delayQueue{
		name:    name,
		waiting: make(chan delayedSend, delayQueueSize),
		done:    make(chan struct{}),
	}
	q.ctx, q.halt = context.WithCancel(context.Background())
	go q.run()
	return q
}

func (q *delayQueue) run() {
	defer close(q.done)
	for {
		var next delayedSend
		select {
		case <-q.ctx.Done():
			return
		case next = <-q.waiting:
		}
		q.holding.Store(true)
		select {
		case <-q.ctx.Done():
		case <-time.After(time.Until(next.due)):
		}
		// Both may have been ready.
		if q.ctx.Err() != nil {
			return
		}
		if err := next.send(q.ctx.Done()); err != nil {
			var pending *pendingError
			// Cut short by the stop, so it counts as dropped.
			if errors.As(err, &pending) && q.ctx.Err() != nil {
				return
			}
			log.Warn(Attention("error sending to %s after its delay: %s", q.name, err))
			if pending != nil {
				q.again(next)
			}
		}
		q.holding.Store(false)
	}
}

// again queues a send that failed once more, unless it has had its tries.
func (q *delayQueue) again(d delayedSend) {
	if d.tries++; d.tries >= maxSendStarts {
		log.Error(Attention("%s: a delayed message could not be sent in %d tries, giving up on it", q.name, d.tries))
		return
	}
	d.due = time.Now().Add(d.wait)
	select {
	case q.waiting <- d:
	default:
		log.Warn(Attention("%s: %d messages are already waiting, dropped one that was to be tried again", q.name, delayQueueSize))
	}
}

// add holds a send for later. Only the store calls it, one call at a time.
func (q *delayQueue) add(d delayedSend) {
	select {
	case q.waiting <- d:
	default:
		q.dropped++
		log.Warn(Attention("%s: %d messages are already waiting, dropped one (%d dropped so far)", q.name, delayQueueSize, q.dropped))
	}
}

// Close stops the queue, waiting a while for a send in progress, and logs how
// many messages that leaves unsent.
func (q *delayQueue) Close() (err error) {
	q.halt()
	select {
	case <-q.done:
	case <-time.After(cancelGrace):
		err = fmt.Errorf("%s: a delayed send did not end", q.name)
	}
	n := len(q.waiting)
	if q.holding.Load() {
		n++
	}
	if n > 0 {
		log.Warn(Attention("%s: stopping, dropped %d delayed messages", q.name, n))
	}
	return err
}

// later queues a send for the delayed receiver key. Once the store is closed
// there is nothing to run it, so it is dropped.
func (s *store) later(key delayKey, name string, d delayedSend) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.closed {
		log.Warn(Attention("%s: stopping, dropped a delayed message", name))
		return
	}
	q := s.delays[key]
	if q == nil {
		q = newDelayQueue(name)
		s.delays[key] = q
	}
	q.add(d)
}

// hold queues d for a, which is to be sent after wait. The message is copied,
// as the steps that follow may change it.
func hold(s *store, a Receiver, d Delivery, wait time.Duration) {
	d.Message = maps.Clone(d.Message)
	// Sent from the queue's goroutine, after the message is finished with.
	d.skipped = nil
	s.later(delayKey{d.Step, a.info().block}, a.Name(), delayedSend{
		due:  time.Now().Add(wait),
		wait: wait,
		send: func(stop <-chan struct{}) error {
			d.stop = stop
			return sendTo(s, a, d)
		},
	})
}
