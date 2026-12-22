package app

import (
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// Messages intake did not keep, by reason.
var DroppedMessages core.Tally[string]

func countDropped(source, reason string) {
	DroppedMessages.Add(reason)
	log.Debug(core.Aside("dropped a message from %s: %s (%d dropped so far)", source, reason, DroppedMessages.Total()))
}
