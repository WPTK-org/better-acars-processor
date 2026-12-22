package core_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Text from a service has no control characters and at most 200 characters.
func TestRemoteTextCapped(t *testing.T) {
	long := strings.Repeat("é", 500)
	if got := core.CleanRemoteText(long); len([]rune(got)) != core.RemoteTextLimit {
		t.Errorf("%d characters, want %d", len([]rune(got)), core.RemoteTextLimit)
	}
	if got := core.CleanRemoteText("one\ntwo\x1b[31m\x00 three\tfour"); got != "one two[31m three four" {
		t.Errorf("got %q", got)
	}
	try := core.TryOf(time.Now(), 0, errors.New(strings.Repeat("x", 300)+"\x07"))
	if len(try.Error) != core.RemoteTextLimit || try.OK {
		t.Errorf("try %+v", try)
	}
}

// The status of a reply comes back with it, success or not.
func TestDoRequestReturnsStatus(t *testing.T) {
	for _, status := range []int{http.StatusCreated, http.StatusNoContent, http.StatusServiceUnavailable} {
		server := testutil.Answers(t, status, "")
		req, err := core.NewRequest(http.MethodGet, server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, _, got, err := core.DoRequestStatus(req, core.ReplyLimit)
		var statusError *core.StatusError
		if got != status || (status == http.StatusServiceUnavailable) != errors.As(err, &statusError) {
			t.Errorf("status %d came back as %d, error %v", status, got, err)
		}
	}
}

func sendRows() []core.TraceRow {
	return []core.TraceRow{
		{StepID: "s1", Kind: core.KindSend, Module: "WebHookReceiver", Result: core.ResultNotReached},
		{StepID: "s1", Kind: core.KindSend, Module: "DiscordReceiver", Result: core.ResultNotReached},
	}
}

// The state follows the rows, and is final only when nothing is left to wait for.
func TestTraceStateFollowsTheRows(t *testing.T) {
	trace := core.NewTrace()
	var published int
	trace.OnChange(func(*core.Trace) { published++ })
	trace.Begin(core.TraceHead{}, sendRows())
	web, discord := &core.SendRef{T: trace, I: 0}, &core.SendRef{T: trace, I: 1}
	discord.Wait()
	web.Result(core.ResultSent, false)
	trace.EndProcess(time.Millisecond, false)
	if got := trace.Snapshot(); got.State != core.StateWaiting || trace.Settled() || published != 1 {
		t.Fatalf("state %q, settled %v, published %d", got.State, trace.Settled(), published)
	}
	discord.Result(core.ResultSent, false)
	discord.Done()
	if got := trace.Snapshot(); got.State != core.StateSent || !trace.Settled() || published != 2 {
		t.Fatalf("state %q, settled %v, published %d", got.State, trace.Settled(), published)
	}
	if !trace.Claim() || trace.Claim() {
		t.Error("a trace is claimed once")
	}
}

// A send left for the next start is failed until Work says it is held.
func TestTraceHold(t *testing.T) {
	trace := core.NewTrace()
	trace.Begin(core.TraceHead{}, sendRows())
	(&core.SendRef{T: trace, I: 0}).Result(core.ResultFailed, true)
	trace.EndProcess(time.Millisecond, true)
	if got := trace.Snapshot(); got.State != core.StateFailed || trace.Settled() {
		t.Fatalf("state %q, settled %v", got.State, trace.Settled())
	}
	trace.Hold()
	got := trace.Snapshot()
	if got.State != core.StateHeld || got.StepID != "s1" || got.Rows[0].Result != core.ResultHeld || !trace.Settled() {
		t.Errorf("state %q, step %q, rows %+v", got.State, got.StepID, got.Rows)
	}
}
