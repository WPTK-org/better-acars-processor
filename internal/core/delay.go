package core

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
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

// DelayFor is the time Delay asks for, 0 if unset.
func (p PublicationDelay) DelayFor() (time.Duration, error) {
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
var DelayQueueSize = 5000

// Why a delayed send was dropped, as the trace says it.
const (
	stoppedWhy = "stopped before it was sent"
	fullWhy    = "too many were waiting to be sent"
)

// DelayKey is the delayed receiver a queue belongs to.
type DelayKey struct {
	Step  int
	Block string
}

type DelayedSend struct {
	Due time.Time
	// The delay it was held for, and how often sending it has failed.
	Wait  time.Duration
	tries int
	// Send ends its waits when stop is closed.
	Send func(stop <-chan struct{}) error
	// The send row of the message's trace, nil without one. The queue ends its
	// wait when the send is over, one way or another.
	Ref *SendRef
}

// send is Send, with a panic in it as its error: that must not end the program.
func (d DelayedSend) send(stop <-chan struct{}) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	return d.Send(stop)
}

// DelayQueue sends one receiver's messages in the order they came, each once
// it is due. The delay of a receiver is constant, so that order is also the
// order they are due in.
type DelayQueue struct {
	name    string
	waiting chan DelayedSend
	// Done once the queue is told to stop.
	ctx  context.Context
	halt context.CancelFunc
	// Set while run holds a message that has not been sent.
	holding atomic.Bool
	// Closed when run returns.
	Done    chan struct{}
	dropped int
}

func newDelayQueue(name string) *DelayQueue {
	q := &DelayQueue{
		name:    name,
		waiting: make(chan DelayedSend, DelayQueueSize),
		Done:    make(chan struct{}),
	}
	q.ctx, q.halt = context.WithCancel(context.Background())
	go q.Run()
	return q
}

func (q *DelayQueue) Run() {
	defer close(q.Done)
	for {
		var next DelayedSend
		select {
		case <-q.ctx.Done():
			return
		case next = <-q.waiting:
		}
		q.holding.Store(true)
		select {
		case <-q.ctx.Done():
		case <-time.After(time.Until(next.Due)):
		}
		// Both may have been ready.
		if q.ctx.Err() != nil {
			next.Ref.Dropped(stoppedWhy)
			return
		}
		if err := next.send(q.ctx.Done()); err != nil {
			var pending *PendingError
			// Cut short by the stop, so it counts as dropped.
			if errors.As(err, &pending) && q.ctx.Err() != nil {
				next.Ref.Dropped(stoppedWhy)
				return
			}
			log.Warn(Attention("error sending to %s after its delay: %s", q.name, err))
			if pending == nil || !q.again(next) {
				next.Ref.Done()
			}
		} else {
			next.Ref.Done()
		}
		q.holding.Store(false)
	}
}

// again queues a send that failed once more, unless it has had its tries. It
// reports whether it did.
func (q *DelayQueue) again(d DelayedSend) bool {
	if d.tries++; d.tries >= MaxSendStarts {
		log.Error(Attention("%s: a delayed message could not be sent in %d tries, giving up on it", q.name, d.tries))
		return false
	}
	d.Due = time.Now().Add(d.Wait)
	select {
	case q.waiting <- d:
		d.Ref.Again()
		return true
	default:
		log.Warn(Attention("%s: %d messages are already waiting, dropped one that was to be tried again", q.name, DelayQueueSize))
		return false
	}
}

// Add holds a send for later. Only the store calls it, one call at a time.
func (q *DelayQueue) Add(d DelayedSend) {
	select {
	case q.waiting <- d:
	default:
		q.dropped++
		d.Ref.Dropped(fullWhy)
		log.Warn(Attention("%s: %d messages are already waiting, dropped one (%d dropped so far)", q.name, DelayQueueSize, q.dropped))
	}
}

// Close stops the queue, waiting a while for a send in progress, and logs how
// many messages that leaves unsent.
func (q *DelayQueue) Close() error {
	_, err := q.close()
	return err
}

// close is Close, and says how many messages it dropped.
func (q *DelayQueue) close() (dropped int, err error) {
	q.halt()
	select {
	case <-q.Done:
	case <-time.After(CancelGrace):
		err = fmt.Errorf("%s: a delayed send did not end", q.name)
	}
	n := len(q.waiting)
	if q.holding.Load() {
		n++
	}
	// What is left in the queue will not be sent.
	for drained := false; !drained; {
		select {
		case d := <-q.waiting:
			d.Ref.Dropped(stoppedWhy)
		default:
			drained = true
		}
	}
	if n > 0 {
		log.Warn(Attention("%s: stopping, dropped %d delayed messages", q.name, n))
	}
	return n, err
}

// Later queues a send for the delayed receiver key. Once the store is closed
// there is nothing to run it, so it is dropped.
func (s *Store) Later(key DelayKey, name string, d DelayedSend) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.closed {
		log.Warn(Attention("%s: stopping, dropped a delayed message", name))
		d.Ref.Dropped(stoppedWhy)
		return
	}
	q := s.Delays[key]
	if q == nil {
		q = newDelayQueue(name)
		s.Delays[key] = q
	}
	q.Add(d)
}

// WaitingDelayed is how many delayed sends are in memory, the one being waited
// for included. They are lost at a stop.
func (s *Store) WaitingDelayed() int {
	s.lock.Lock()
	defer s.lock.Unlock()
	n := 0
	for _, q := range s.Delays {
		select {
		case <-q.Done:
			// Stopped: what it held is dropped, not waiting.
			continue
		default:
		}
		n += len(q.waiting)
		if q.holding.Load() {
			n++
		}
	}
	return n
}
