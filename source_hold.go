package main

import (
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
	timer   *time.Timer
}

// longestHold is the blocks waiting, by which block each is.
type longestHold struct {
	mu     sync.Mutex
	blocks map[string]*heldBlock
	// Set by flush: from then on nothing is held.
	flushed bool
	// Blocks whose wait ended that are still being delivered.
	releasing sync.WaitGroup
}

// add holds a block, or swaps it in for a shorter copy of it already held. The
// wait starts at the first copy.
func (h *longestHold) add(block string, length int, wait time.Duration, deliver func()) {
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
	held := &heldBlock{length: length, deliver: deliver}
	held.timer = time.AfterFunc(wait, func() { h.release(block, held) })
	h.blocks[block] = held
}

func (h *longestHold) release(block string, held *heldBlock) {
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

// flush lets everything held go on at once, ends holding, and returns how many
// blocks were held once they and those already on their way are delivered.
func (h *longestHold) flush() int {
	h.mu.Lock()
	blocks := h.blocks
	h.blocks, h.flushed = nil, true
	h.mu.Unlock()
	for _, held := range blocks {
		held.timer.Stop()
		held.deliver()
	}
	h.releasing.Wait()
	return len(blocks)
}
