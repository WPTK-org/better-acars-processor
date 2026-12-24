package core_test

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

type closerThatHangs struct{ until chan struct{} }

func (c *closerThatHangs) Close() error { <-c.until; return nil }

type closerThatCounts struct{ closed int }

func (c *closerThatCounts) Close() error { c.closed++; return nil }

// A file on a share that is gone never closes. A stop and an Apply leave it
// behind after a while, say so, and close the rest.
func TestStoreCloseDoesNotWaitForEver(t *testing.T) {
	logs := testutil.CaptureLogs(t)
	synctest.Test(t, func(t *testing.T) {
		s := core.NewStore()
		hangs, counts := &closerThatHangs{make(chan struct{})}, &closerThatCounts{}
		core.Keep(s, "hangs", func() *closerThatHangs { return hangs })
		core.Keep(s, "counts", func() *closerThatCounts { return counts })
		ended := make(chan struct{})
		start := time.Now()
		go func() { s.Close(); close(ended) }()
		select {
		case <-ended:
		case <-time.After(time.Hour):
			t.Error("the stop hangs")
		}
		if waited := time.Since(start); waited != core.CancelGrace {
			t.Errorf("the stop took %s, want %s", waited, core.CancelGrace)
		}
		if counts.closed != 1 {
			t.Errorf("the other was closed %d times, want once", counts.closed)
		}
		close(hangs.until)
	})
	if got := logs.String(); !strings.Contains(got, "closerThatHangs") || strings.Contains(got, "closerThatCounts") {
		t.Errorf("the log does not say what did not close: %s", got)
	}
}
