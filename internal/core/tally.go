package core

import (
	"sync"
	"sync/atomic"
)

// Tally is a set of atomic counters, one per key.
type Tally[K comparable] struct{ M sync.Map }

func (t *Tally[K]) Add(key K) {
	n, _ := t.M.LoadOrStore(key, new(atomic.Uint64))
	n.(*atomic.Uint64).Add(1)
}

func (t *Tally[K]) Snapshot() map[K]uint64 {
	all := map[K]uint64{}
	t.M.Range(func(key, n any) bool {
		all[key.(K)] = n.(*atomic.Uint64).Load()
		return true
	})
	return all
}

func (t *Tally[K]) Total() (sum uint64) {
	for _, n := range t.Snapshot() {
		sum += n
	}
	return sum
}

// Sends, by receiver.
var SentTo, SendFailures Tally[string]
