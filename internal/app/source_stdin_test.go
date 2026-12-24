package app_test

import (
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Bad lines are skipped, and the reader returns at the end of its input
// instead of spinning or exiting the program.
func TestStdinSkipsBadLinesAndStopsAtEOF(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	input := "not json\n\n[1]\n{\"other\":1}\n" +
		line(madeUpACARS, strings.Repeat("A", app.MaxLineBytes)) +
		line(madeUpACARS, "FIRST") +
		// The last line needs no newline.
		strings.TrimSuffix(line(madeUpVDLM2, "SECOND"), "\n")
	q := app.NewMessageQueue(10)
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.ReadStdin(strings.NewReader(input), q)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the reader did not return at EOF")
	}
	for _, want := range []string{"FIRST", "SECOND"} {
		if got := nextText(t, q.Messages); got != want {
			t.Errorf("got %.20q, want %q", got, want)
		}
	}
	if len(q.Messages) != 0 {
		t.Errorf("%d more messages queued", len(q.Messages))
	}
}

// Standard input can wait, so a full queue without a database holds the reader
// instead of dropping messages (B12).
func TestStdinWaitsForRoom(t *testing.T) {
	testutil.Bubble(t, stdinWaitsForRoom)
}

func stdinWaitsForRoom(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	q := app.NewMessageQueue(1)
	before := app.QueueDrops.Load()
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.ReadStdin(strings.NewReader(line(madeUpACARS, "ONE")+line(madeUpVDLM2, "TWO")+line(madeUpACARS, "THREE")), q)
	}()
	// Let the reader fill the queue before anything is taken from it.
	select {
	case <-done:
		t.Error("the reader did not wait")
	case <-time.After(time.Hour):
	}
	for _, want := range []string{"ONE", "TWO", "THREE"} {
		if got := nextText(t, q.Messages); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	<-done
	if got := app.QueueDrops.Load() - before; got != 0 {
		t.Errorf("dropped %d", got)
	}
}
