package main

import (
	"strings"
	"testing"
	"time"
)

// Bad lines are skipped, and the reader returns at the end of its input
// instead of spinning or exiting the program.
func TestStdinSkipsBadLinesAndStopsAtEOF(t *testing.T) {
	useConfig(t, Config{})
	newTestDB(t)
	input := "not json\n\n[1]\n{\"other\":1}\n" +
		line(madeUpACARS, strings.Repeat("A", maxLineBytes)) +
		line(madeUpACARS, "FIRST") +
		// The last line needs no newline.
		strings.TrimSuffix(line(madeUpVDLM2, "SECOND"), "\n")
	q := newMessageQueue(10)
	done := make(chan struct{})
	go func() {
		defer close(done)
		readStdin(strings.NewReader(input), q)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the reader did not return at EOF")
	}
	for _, want := range []string{"FIRST", "SECOND"} {
		if got := nextText(t, q.messages); got != want {
			t.Errorf("got %.20q, want %q", got, want)
		}
	}
	if len(q.messages) != 0 {
		t.Errorf("%d more messages queued", len(q.messages))
	}
}

// Standard input can wait, so a full queue without a database holds the reader
// instead of dropping messages (B12).
func TestStdinWaitsForRoom(t *testing.T) {
	useConfig(t, Config{})
	newTestDB(t)
	q := newMessageQueue(1)
	before := queueDrops.Load()
	done := make(chan struct{})
	go func() {
		defer close(done)
		readStdin(strings.NewReader(line(madeUpACARS, "ONE")+line(madeUpVDLM2, "TWO")+line(madeUpACARS, "THREE")), q)
	}()
	// Let the reader fill the queue before anything is taken from it.
	select {
	case <-done:
		t.Error("the reader did not wait")
	case <-time.After(time.Second):
	}
	for _, want := range []string{"ONE", "TWO", "THREE"} {
		if got := nextText(t, q.messages); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	<-done
	if got := queueDrops.Load() - before; got != 0 {
		t.Errorf("dropped %d", got)
	}
}
