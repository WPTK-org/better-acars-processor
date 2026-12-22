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
	// Format and separator characters can spoof or break the page's layout too.
	for name, in := range map[string]string{
		"bidi override":   "ab\u202ecd",
		"bidi isolate":    "ab\u2066cd",
		"zero width":      "ab\u200bcd",
		"byte order mark": "ab\ufeffcd",
	} {
		if got := core.CleanRemoteText(in); got != "abcd" {
			t.Errorf("%s: got %q", name, got)
		}
	}
	if got := core.CleanRemoteText("ab\u2028cd\u2029ef"); got != "ab cd ef" {
		t.Errorf("line separators: got %q", got)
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
	if snap, claimed := trace.SnapshotClaim(); !claimed || snap.State != core.StateSent {
		t.Errorf("claimed %v with state %q", claimed, snap.State)
	}
	if _, claimed := trace.SnapshotClaim(); claimed {
		t.Error("a trace is claimed once")
	}
}

// What is claimed is the copy that was settled, and an unsettled trace is not claimed.
func TestSnapshotClaimIsOfTheSettledCopy(t *testing.T) {
	trace := core.NewTrace()
	trace.Begin(core.TraceHead{}, sendRows()[:1])
	ref := &core.SendRef{T: trace, I: 0}
	ref.Wait()
	trace.EndProcess(time.Millisecond, false)
	snap, claimed := trace.SnapshotClaim()
	if claimed || snap.State != core.StateWaiting {
		t.Errorf("claimed %v with state %q while waiting", claimed, snap.State)
	}
	ref.Result(core.ResultSent, false)
	ref.Done()
	snap, claimed = trace.SnapshotClaim()
	if !claimed || snap.State != core.StateSent || snap.Rows[0].Result != core.ResultSent {
		t.Errorf("claimed %v with state %q, rows %+v", claimed, snap.State, snap.Rows)
	}
	if _, again := snap.SnapshotClaim(); again {
		t.Error("a copy can be claimed")
	}
}

// A web address is cleaned but not cut short, which would break it.
func TestRemoteLink(t *testing.T) {
	long := "https://example.test/" + strings.Repeat("a", 500)
	if got, ok := core.CleanRemoteLink(long); !ok || got != long {
		t.Errorf("a long address came back as %d characters, ok %v", len(got), ok)
	}
	if got, ok := core.CleanRemoteLink("https://example.test/a\nb\u202e"); !ok || got != "https://example.test/a b" {
		t.Errorf("got %q, ok %v", got, ok)
	}
	if _, ok := core.CleanRemoteLink("https://example.test/" + strings.Repeat("a", 3000)); ok {
		t.Error("an address of 3,000 characters was kept")
	}
}

// A delayed send dropped because the queue stopped or was full is failed, with
// the reason in plain words, and its trace ends. It is not held: nothing of a
// delayed send is left for the next start.
func TestDroppedDelayedSend(t *testing.T) {
	old := core.DelayQueueSize
	core.DelayQueueSize = 1
	t.Cleanup(func() { core.DelayQueueSize = old })
	state := core.NewStore()
	var traces []*core.Trace
	later := func() {
		trace := core.NewTrace()
		trace.Begin(core.TraceHead{}, sendRows()[:1])
		ref := &core.SendRef{T: trace, I: 0}
		ref.Wait()
		trace.EndProcess(time.Millisecond, false)
		traces = append(traces, trace)
		state.Later(core.DelayKey{Step: 1, Block: "Webhook"}, "Webhook", core.DelayedSend{
			Due: time.Now().Add(time.Hour), Send: func(<-chan struct{}) error { return nil }, Ref: ref})
	}
	// One is held by the queue and one waits in it; the rest do not fit.
	for range 4 {
		later()
	}
	state.Close()
	// And one that comes after the stop.
	later()
	reasons := map[string]bool{}
	for i, trace := range traces {
		got := trace.Snapshot()
		row := got.Rows[0]
		if row.Result != core.ResultFailed || got.State != core.StateFailed || !trace.Settled() || len(row.Tries) == 0 {
			t.Errorf("message %d: state %q, settled %v, row %+v", i, got.State, trace.Settled(), row)
			continue
		}
		reasons[row.Tries[len(row.Tries)-1].Error] = true
	}
	if len(reasons) != 2 || !reasons["stopped before it was sent"] || !reasons["too many were waiting to be sent"] {
		t.Errorf("reasons %v", reasons)
	}
}
