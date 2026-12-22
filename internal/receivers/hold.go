package main

import (
	"maps"
	"time"
)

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
