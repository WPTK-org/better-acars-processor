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

// closerWithTime is one that says how long its Close may take, and takes less or never ends.
type closerWithTime struct {
	closerThatHangs
	takes, limit time.Duration
}

func (c *closerWithTime) CloseLimit() time.Duration { return c.limit }

func (c *closerWithTime) Close() error {
	select {
	case <-c.until:
	case <-time.After(c.takes):
	}
	return nil
}

// Only what asks for more time gets it: a renewal of a sign-in must reach the token
// file, and a file on a share that is gone is still left behind after CancelGrace.
func TestStoreCloseWaitsAsLongAsIsAsked(t *testing.T) {
	for name, c := range map[string]struct {
		takes, want time.Duration
		left        bool
	}{
		"ends in its time": {14 * time.Second, 14 * time.Second, false},
		"does not end":     {time.Hour, 25 * time.Second, true},
	} {
		logs := testutil.CaptureLogs(t)
		synctest.Test(t, func(t *testing.T) {
			until := make(chan struct{})
			s := core.NewStore()
			core.Keep(s, "asks", func() *closerWithTime { return &closerWithTime{closerThatHangs{until}, c.takes, 25 * time.Second} })
			core.Keep(s, "hangs", func() *closerThatHangs { return &closerThatHangs{until} })
			start := time.Now()
			ended := make(chan struct{})
			go func() { s.Close(); close(ended) }()
			time.Sleep(core.CancelGrace + time.Second)
			if !strings.Contains(logs.String(), "closerThatHangs") {
				t.Errorf("%s: the other is not left behind after %s", name, core.CancelGrace)
			}
			<-ended
			if waited := time.Since(start); waited != c.want || strings.Contains(logs.String(), "closerWithTime") != c.left {
				t.Errorf("%s: the stop took %s, want %s, and says: %s", name, waited, c.want, logs)
			}
			close(until)
		})
	}
}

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
