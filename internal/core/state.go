package main

import (
	"io"
	"sync"

	log "github.com/sirupsen/logrus"
)

// store is what the modules remember from one message to the next: caches,
// rate limits and clients. A run makes one at the start and closes it at
// shutdown.
type store struct {
	lock sync.Mutex
	kept map[any]any
	// The delayed receivers' queues.
	delays map[delayKey]*delayQueue
	closed bool
}

func newStore() *store {
	return &store{kept: map[any]any{}, delays: map[delayKey]*delayQueue{}}
}

// keep returns what s holds under key, made on first use. Each module has its
// own type of key, so that modules cannot reach each other's state.
func keep[T any](s *store, key any, make func() T) T {
	s.lock.Lock()
	defer s.lock.Unlock()
	value, ok := s.kept[key]
	if !ok {
		value = make()
		s.kept[key] = value
	}
	return value.(T)
}

// close stops the delayed sends, closes what was kept and can be, forgets
// everything and drops the connections kept open for reuse.
func (s *store) close() {
	s.lock.Lock()
	s.closed = true
	delays := s.delays
	s.delays = map[delayKey]*delayQueue{}
	s.lock.Unlock()
	// First, and without the lock: a send in progress uses what is kept.
	// All are told before any is waited for, so that none goes on sending.
	for _, q := range delays {
		q.halt()
	}
	var stopping sync.WaitGroup
	for _, q := range delays {
		stopping.Go(func() { closeKept(q) })
	}
	stopping.Wait()

	s.lock.Lock()
	kept := s.kept
	s.kept = map[any]any{}
	s.lock.Unlock()
	// Again, all are told before any is waited for, so that the waits overlap.
	for _, value := range kept {
		if h, ok := value.(interface{ halt() }); ok {
			h.halt()
		}
	}
	var closing sync.WaitGroup
	for _, value := range kept {
		if c, ok := value.(io.Closer); ok {
			closing.Go(func() { closeKept(c) })
		}
	}
	closing.Wait()
	httpClient.CloseIdleConnections()
}

func closeKept(c io.Closer) {
	if err := c.Close(); err != nil {
		log.Warn(Attention("stopping: %v", err))
	}
}
