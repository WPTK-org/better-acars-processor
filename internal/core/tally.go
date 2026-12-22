package main

import (
	"sync"
	"sync/atomic"
)

// tally is a set of atomic counters, one per key.
type tally[K comparable] struct{ m sync.Map }

func (t *tally[K]) add(key K) {
	n, _ := t.m.LoadOrStore(key, new(atomic.Uint64))
	n.(*atomic.Uint64).Add(1)
}

func (t *tally[K]) snapshot() map[K]uint64 {
	all := map[K]uint64{}
	t.m.Range(func(key, n any) bool {
		all[key.(K)] = n.(*atomic.Uint64).Load()
		return true
	})
	return all
}

func (t *tally[K]) total() (sum uint64) {
	for _, n := range t.snapshot() {
		sum += n
	}
	return sum
}

// Sends, by receiver.
var sentTo, sendFailures tally[string]
