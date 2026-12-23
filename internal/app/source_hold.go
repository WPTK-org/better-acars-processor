package app

import (
	"maps"
	"slices"
	"sync"
	"time"
)

// A feed that says nothing about a block's status can deliver one block more
// than once, some copies cut short. With Intake.WaitForLongestSeconds, such a
// block waits that long and only its longest copy goes on. Block texts are
// never joined: that is the decoder's work.

type heldBlock struct {
	length  int
	deliver func()
	// timer is nil on a hold that runs on a clock of its own.
	timer *time.Timer
	// due is when the wait ends on such a clock, and order which block came first.
	due   time.Time
	order int
	block string
}

// LongestHold is the blocks waiting, by which block each is.
type LongestHold struct {
	mu     sync.Mutex
	blocks map[string]*heldBlock
	// Set by flush: from then on nothing is held.
	flushed bool
	// Blocks whose wait ended that are still being delivered.
	releasing sync.WaitGroup
	// now, when set, is the hold's clock: no timer runs, and ReleaseDue ends the
	// waits. A replay sets it to the time of the recorded lines, so that what
	// merges does not depend on how fast the lines are read.
	now   func() time.Time
	count int
}

// SetClock makes the hold wait by now instead of by the wall clock. It is set
// before the first Add.
func (h *LongestHold) SetClock(now func() time.Time) {
	h.mu.Lock()
	h.now = now
	h.mu.Unlock()
}

// Len is how many blocks are held.
func (h *LongestHold) Len() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.blocks)
}

// ReleaseDue delivers, oldest first, the blocks whose wait has ended by at, on
// a hold with a clock of its own.
func (h *LongestHold) ReleaseDue(at time.Time) {
	h.mu.Lock()
	var due []*heldBlock
	for block, held := range h.blocks {
		if !held.due.After(at) {
			due = append(due, held)
			delete(h.blocks, block)
		}
	}
	h.mu.Unlock()
	slices.SortFunc(due, func(a, b *heldBlock) int {
		if c := a.due.Compare(b.due); c != 0 {
			return c
		}
		return a.order - b.order
	})
	for _, held := range due {
		held.deliver()
	}
}

// Add holds a block, or swaps it in for a shorter copy of it already held. The
// wait starts at the first copy.
func (h *LongestHold) Add(block string, length int, wait time.Duration, deliver func()) {
	h.mu.Lock()
	if h.flushed {
		h.mu.Unlock()
		deliver()
		return
	}
	defer h.mu.Unlock()
	if held := h.blocks[block]; held != nil {
		if length > held.length {
			held.length, held.deliver = length, deliver
		}
		countDropped("a feed without block status", "shorter copy of a block")
		return
	}
	if h.blocks == nil {
		h.blocks = map[string]*heldBlock{}
	}
	h.count++
	held := &heldBlock{length: length, deliver: deliver, order: h.count, block: block}
	if h.now != nil {
		held.due = h.now().Add(wait)
	} else {
		held.timer = time.AfterFunc(wait, func() { h.release(block, held) })
	}
	h.blocks[block] = held
}

func (h *LongestHold) release(block string, held *heldBlock) {
	h.mu.Lock()
	// flush, or a later block of the same name, may have got here first.
	mine := h.blocks[block] == held
	if mine {
		delete(h.blocks, block)
		h.releasing.Add(1)
	}
	h.mu.Unlock()
	if mine {
		defer h.releasing.Done()
		held.deliver()
	}
}

// Flush lets everything held go on at once, ends holding, and returns how many
// blocks were held once they and those already on their way are delivered.
func (h *LongestHold) Flush() int {
	h.mu.Lock()
	blocks := h.blocks
	h.blocks, h.flushed = nil, true
	h.mu.Unlock()
	// In the order they came, so that a flush does not depend on the map.
	all := slices.SortedFunc(maps.Values(blocks), func(a, b *heldBlock) int { return a.order - b.order })
	for _, held := range all {
		if held.timer != nil {
			held.timer.Stop()
		}
		held.deliver()
	}
	h.releasing.Wait()
	return len(blocks)
}
