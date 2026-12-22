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
	queue := make(chan APMessageQeueueItem, 10)
	done := make(chan struct{})
	go func() {
		defer close(done)
		readStdin(strings.NewReader(input), queue)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the reader did not return at EOF")
	}
	for _, want := range []string{"FIRST", "SECOND"} {
		if got := nextText(t, queue); got != want {
			t.Errorf("got %.20q, want %q", got, want)
		}
	}
	if len(queue) != 0 {
		t.Errorf("%d more messages queued", len(queue))
	}
}
