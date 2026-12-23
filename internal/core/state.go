package core

import (
	"io"
	"sync"
	"sync/atomic"

	log "github.com/sirupsen/logrus"
)

// Store is what the modules remember from one message to the next: caches,
// rate limits and clients. A run makes one at the start and closes it at
// shutdown.
type Store struct {
	lock sync.Mutex
	Kept map[any]any
	// The delayed receivers' queues.
	Delays map[DelayKey]*DelayQueue
	closed bool
}

func NewStore() *Store {
	return &Store{Kept: map[any]any{}, Delays: map[DelayKey]*DelayQueue{}}
}

// Keep returns what s holds under key, made on first use. Each module has its
// own type of key, so that modules cannot reach each other's state.
func Keep[T any](s *Store, key any, make func() T) T {
	s.lock.Lock()
	defer s.lock.Unlock()
	value, ok := s.Kept[key]
	if !ok {
		value = make()
		s.Kept[key] = value
	}
	return value.(T)
}

// Close stops the delayed sends, closes what was kept and can be, forgets
// everything and drops the connections kept open for reuse.
func (s *Store) Close() { s.CloseDropped() }

// CloseDropped is Close, and returns how many delayed sends it dropped: those
// that were waiting, and the one being waited for.
func (s *Store) CloseDropped() (dropped int) {
	s.lock.Lock()
	s.closed = true
	delays := s.Delays
	s.Delays = map[DelayKey]*DelayQueue{}
	s.lock.Unlock()
	// First, and without the lock: a send in progress uses what is kept.
	// All are told before any is waited for, so that none goes on sending.
	for _, q := range delays {
		q.halt()
	}
	var stopping sync.WaitGroup
	var lost atomic.Int64
	for _, q := range delays {
		stopping.Go(func() {
			n, err := q.close()
			lost.Add(int64(n))
			if err != nil {
				log.Warn(Attention("stopping: %v", err))
			}
		})
	}
	stopping.Wait()

	s.lock.Lock()
	kept := s.Kept
	s.Kept = map[any]any{}
	s.lock.Unlock()
	// Again, all are told before any is waited for, so that the waits overlap.
	for _, value := range kept {
		if h, ok := value.(interface{ Halt() }); ok {
			h.Halt()
		}
	}
	var closing sync.WaitGroup
	for _, value := range kept {
		if c, ok := value.(io.Closer); ok {
			closing.Go(func() { closeKept(c) })
		}
	}
	closing.Wait()
	HTTPClient.CloseIdleConnections()
	return int(lost.Load())
}

func closeKept(c io.Closer) {
	if err := c.Close(); err != nil {
		log.Warn(Attention("stopping: %v", err))
	}
}
