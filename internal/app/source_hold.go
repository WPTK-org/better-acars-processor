package app

import (
	"container/list"
	"slices"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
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
	// due is when the wait ends on such a clock.
	due   time.Time
	block string
	// Its place in LongestHold.order.
	place *list.Element
}

// maxHeld is the most blocks held at once. A held message is not saved yet and
// takes about 10 KB, or 140 KB with a text of 60,000 characters, and a stranger can
// send as many as fit in the wait.
const maxHeld = 1000

// LongestHold is the blocks waiting, by which block each is.
type LongestHold struct {
	mu     sync.Mutex
	blocks map[string]*heldBlock
	// The same blocks in the order they came.
	order list.List
	// Set by flush: from then on nothing is held.
	flushed bool
	// Blocks whose wait ended that are still being delivered.
	releasing sync.WaitGroup
	// now, when set, is the hold's clock: no timer runs, and ReleaseDue ends the
	// waits. A replay sets it to the time of the recorded lines, so that what
	// merges does not depend on how fast the lines are read.
	now func() time.Time
}

// remove ends the hold of a block. The caller has the lock.
func (h *LongestHold) remove(held *heldBlock) {
	delete(h.blocks, held.block)
	h.order.Remove(held.place)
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
	for next := h.order.Front(); next != nil; {
		held := next.Value.(*heldBlock)
		next = next.Next()
		if !held.due.After(at) {
			due = append(due, held)
			h.remove(held)
		}
	}
	h.mu.Unlock()
	slices.SortStableFunc(due, func(a, b *heldBlock) int { return a.due.Compare(b.due) })
	for _, held := range due {
		held.deliver()
	}
}

// Add holds a block, or swaps it in for a shorter copy of it already held. The
// wait starts at the first copy. When too many are held, the oldest goes on early.
func (h *LongestHold) Add(block string, length int, wait time.Duration, deliver func()) {
	h.mu.Lock()
	if h.flushed {
		h.mu.Unlock()
		deliver()
		return
	}
	if held := h.blocks[block]; held != nil {
		if length > held.length {
			held.length, held.deliver = length, deliver
		}
		h.mu.Unlock()
		countDropped("a feed without block status", "shorter copy of a block")
		return
	}
	if h.blocks == nil {
		h.blocks = map[string]*heldBlock{}
	}
	var oldest *heldBlock
	if len(h.blocks) >= maxHeld {
		oldest = h.order.Front().Value.(*heldBlock)
		h.remove(oldest)
		h.releasing.Add(1)
	}
	held := &heldBlock{length: length, deliver: deliver, block: block}
	if h.now != nil {
		held.due = h.now().Add(wait)
	} else {
		held.timer = time.AfterFunc(wait, func() { h.release(block, held) })
	}
	h.blocks[block] = held
	held.place = h.order.PushBack(held)
	h.mu.Unlock()
	if oldest == nil {
		return
	}
	defer h.releasing.Done()
	if oldest.timer != nil {
		oldest.timer.Stop()
	}
	if n, say := seen.another("hold full"); say {
		log.Warn(core.Attention("%d blocks wait for a longer copy, so the oldest goes on before its time (%d so far)", maxHeld, n))
	}
	oldest.deliver()
}

func (h *LongestHold) release(block string, held *heldBlock) {
	h.mu.Lock()
	// flush, or a later block of the same name, may have got here first.
	mine := h.blocks[block] == held
	if mine {
		h.remove(held)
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
	var all []*heldBlock
	for at := h.order.Front(); at != nil; at = at.Next() {
		all = append(all, at.Value.(*heldBlock))
	}
	h.order.Init()
	h.blocks, h.flushed = nil, true
	h.mu.Unlock()
	for _, held := range all {
		if held.timer != nil {
			held.timer.Stop()
		}
		held.deliver()
	}
	h.releasing.Wait()
	return len(all)
}
