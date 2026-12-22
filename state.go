package main

import "sync"

// store is what the modules remember from one message to the next: caches,
// rate limits and clients. A run makes one at the start and closes it at
// shutdown.
type store struct {
	lock sync.Mutex
	kept map[any]any
}

func newStore() *store { return &store{kept: map[any]any{}} }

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

// close forgets everything and drops the connections kept open for reuse.
func (s *store) close() {
	s.lock.Lock()
	defer s.lock.Unlock()
	clear(s.kept)
	httpClient.CloseIdleConnections()
}
