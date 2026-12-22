package app_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// With KeepPartialBlocks on, a part of a longer message is saved, marked and
// queued, and the program says at startup what that can do to filters.
func TestKeepPartialBlocks(t *testing.T) {
	_, warnings := testutil.LoadWarnings(t, "ACARSProcessorSettings:\n  ACARSHub:\n    Intake: {KeepPartialBlocks: true}\n")
	if !testutil.Containing(warnings, "KeepPartialBlocks is on: partial messages can affect filter results") {
		t.Errorf("warnings %q", warnings)
	}
	testutil.NewTestDB(t)
	q := app.NewMessageQueue(10)
	app.ReadStdin(strings.NewReader(line(`{"assstat":"in progress",`+madeUpACARS[1:], "half a mess")), q)
	if len(q.Messages) != 1 {
		t.Fatalf("queued %d", len(q.Messages))
	}
	if got := (<-q.Messages).APMessage[core.ACARSProcessorPrefix+"Partial"]; got != true {
		t.Errorf("Partial = %v", got)
	}
}

func TestPartialBlocksAreOffAndQuietByDefault(t *testing.T) {
	c, warnings := testutil.LoadWarnings(t, "Steps: []\n")
	if c.ACARSProcessorSettings.ACARSHub.Intake.KeepPartialBlocks || testutil.Containing(warnings, "KeepPartialBlocks") {
		t.Errorf("on by default, warnings %q", warnings)
	}
}
