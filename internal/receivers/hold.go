package receivers

import (
	"maps"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// hold queues d for a, which is to be sent after wait. The message is copied,
// as the steps that follow may change it.
func hold(s *core.Store, a core.Receiver, d core.Delivery, wait time.Duration) {
	d.Message = maps.Clone(d.Message)
	// Sent from the queue's goroutine, after the message is finished with. So it is not
	// noted who has it: if the message comes round again, it is sent again.
	d.Skipped, d.SentTo = nil, nil
	s.Later(core.DelayKey{Step: d.Step, Block: a.Info().Block}, a.Name(), core.DelayedSend{
		Due:  time.Now().Add(wait),
		Wait: wait,
		Ref:  d.Ref,
		Send: func(stop <-chan struct{}) error {
			d.Stop = stop
			return SendTo(s, a, d)
		},
	})
}
