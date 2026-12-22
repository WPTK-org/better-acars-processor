package main

import (
	"strings"
	"testing"
)

// With KeepPartialBlocks on, a part of a longer message is saved, marked and
// queued, and the program says at startup what that can do to filters.
func TestKeepPartialBlocks(t *testing.T) {
	_, warnings := loadWarnings(t, "ACARSProcessorSettings:\n  ACARSHub:\n    Intake: {KeepPartialBlocks: true}\n")
	if !containing(warnings, "KeepPartialBlocks is on: partial messages can affect filter results") {
		t.Errorf("warnings %q", warnings)
	}
	newTestDB(t)
	q := newMessageQueue(10)
	readStdin(strings.NewReader(line(`{"assstat":"in progress",`+madeUpACARS[1:], "half a mess")), q)
	if len(q.messages) != 1 {
		t.Fatalf("queued %d", len(q.messages))
	}
	if got := (<-q.messages).APMessage[ACARSProcessorPrefix+"Partial"]; got != true {
		t.Errorf("Partial = %v", got)
	}
}

func TestPartialBlocksAreOffAndQuietByDefault(t *testing.T) {
	c, warnings := loadWarnings(t, "Steps: []\n")
	if c.ACARSProcessorSettings.ACARSHub.Intake.KeepPartialBlocks || containing(warnings, "KeepPartialBlocks") {
		t.Errorf("on by default, warnings %q", warnings)
	}
}
