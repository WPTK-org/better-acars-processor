package main

import (
	log "github.com/sirupsen/logrus"
)

// Messages intake did not keep, by reason.
var droppedMessages tally[string]

func countDropped(source, reason string) {
	droppedMessages.add(reason)
	log.Debug(Aside("dropped a message from %s: %s (%d dropped so far)", source, reason, droppedMessages.total()))
}
