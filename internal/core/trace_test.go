package core_test

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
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

// A lookup that failed does not make a message that was sent Failed; its row keeps the failure.
func TestFailedAnnotatorDoesNotFailASentMessage(t *testing.T) {
	trace := core.NewTrace()
	rows := append([]core.TraceRow{{StepID: "s1", Kind: core.KindAnnotate, Module: "Tar1090Annotator", Result: core.ResultFailed, Detail: "timed out"}}, sendRows()[:1]...)
	trace.Begin(core.TraceHead{}, rows)
	(&core.SendRef{T: trace, I: 1}).Result(core.ResultSent, false)
	trace.EndProcess(time.Millisecond, false)
	got := trace.Snapshot()
	if got.State != core.StateSent || got.Rows[0].Result != core.ResultFailed {
		t.Fatalf("state %q, annotate row %q", got.State, got.Rows[0].Result)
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

// A next-line character separates like a line separator; joiners belong to the
// text; bidirectional controls, zero-width spaces and byte order marks go.
func TestCleanRemoteSeparatorsAndJoiners(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"next line":        {"ab\u0085cd", "ab cd"},
		"line separator":   {"ab\u2028cd", "ab cd"},
		"zero width join":  {"a\u200db", "a\u200db"},
		"zero width split": {"a\u200cb", "a\u200cb"},
		"zero width space": {"a\u200bb", "ab"},
		"byte order mark":  {"a\ufeffb", "ab"},
		"bidi override":    {"a\u202eb", "ab"},
		"bidi isolate":     {"a\u2066b\u2069", "ab"},
		"left to right":    {"a\u200eb\u200f", "ab"},
	} {
		if got := core.CleanRemoteText(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// Only a number is a level: a string in a hand-built field map is not.
func TestSignalLevelReadsOnlyNumbers(t *testing.T) {
	key := core.ACARSProcessorPrefix + "SignalLeveldB"
	for name, c := range map[string]struct {
		v    any
		want bool
	}{"float": {-3.5, true}, "int": {-3, true}, "string": {" -3 ", false}, "nil": {nil, false}, "bool": {true, false}} {
		if _, ok := core.SignalLevel(core.APMessage{key: c.v}); ok != c.want {
			t.Errorf("%s: ok is %t, want %t", name, ok, c.want)
		}
	}
}

// A signal level of 0 dB is a level, a message without one has none, and the
// frequency is read the same way for the head and for the filters.
func TestHeadLevelZeroIsAValue(t *testing.T) {
	p := core.ACARSProcessorPrefix
	zero := core.HeadOf(core.APMessage{p + "SignalLeveldB": 0.0}, nil, time.Now())
	if zero.Level == nil || *zero.Level != 0 {
		t.Errorf("level %v, want 0", zero.Level)
	}
	if none := core.HeadOf(core.APMessage{}, nil, time.Now()); none.Level != nil || none.Freq != nil {
		t.Errorf("level %v, frequency %v, want neither", none.Level, none.Freq)
	}
	for name, m := range map[string]core.APMessage{
		"MHz":      {p + "FrequencyMHz": 131.55},
		"Hz int":   {p + "FrequencyHz": 131550000},
		"Hz int64": {p + "FrequencyHz": int64(131550000)},
		"Hz float": {p + "FrequencyHz": 131550000.0},
		"both":     {p + "FrequencyMHz": 131.55, p + "FrequencyHz": 1},
	} {
		head := core.HeadOf(m, nil, time.Now())
		if got := core.FrequencyMHz(m); got < 131.549 || got > 131.551 || head.Freq == nil || *head.Freq != got {
			t.Errorf("%s: %v, head %v", name, got, head.Freq)
		}
	}
}

// A send left for the next start is failed until Work says it is held, and a
// failure that will not be tried again is settled as failed.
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

	settled := core.NewTrace()
	settled.Begin(core.TraceHead{}, sendRows())
	(&core.SendRef{T: settled, I: 0}).Result(core.ResultFailed, true)
	settled.EndProcess(time.Millisecond, true)
	settled.Settle()
	if got := settled.Snapshot(); got.State != core.StateFailed || got.Rows[0].Result != core.ResultFailed || !settled.Settled() {
		t.Errorf("state %q, rows %+v, settled %v", got.State, got.Rows, settled.Settled())
	}
}

// What a list keeps of a message is bounded, whatever the feed sends: the text
// and every other field. A message that is not longer than any real one is kept
// whole.
func TestHeadIsCut(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	const long = 900_000
	m := core.ACARSMessage{}
	name := strings.Repeat("N", long)
	for _, field := range []*string{&m.AircraftTailCode, &m.FlightNumber, &m.Label, &m.Sublabel, &m.MessageNumber, &m.SourceTag, &m.StationID, &m.MessageText} {
		*field = name
	}
	fields := m.Prepare()
	fields[core.ACARSProcessorPrefix+"ICAO"], fields[core.ACARSProcessorPrefix+"From"] = name, name
	summary := m.Summary()
	head := reflect.ValueOf(core.HeadOf(fields, &summary, time.Now()))
	for i := range head.NumField() {
		if head.Field(i).Kind() != reflect.String {
			continue
		}
		limit := 256
		if head.Type().Field(i).Name == "Text" {
			limit = 8192
		}
		if got := len([]rune(head.Field(i).String())); got > limit {
			t.Errorf("%s has %d characters, want at most %d", head.Type().Field(i).Name, got, limit)
		}
	}
	text := strings.Repeat("MADE UP ", 1000)
	if got := core.HeadOf(core.APMessage{core.ACARSProcessorPrefix + "MessageText": text}, nil, time.Now()).Text; got != text {
		t.Errorf("a text of %d characters was cut to %d", len(text), len(got))
	}
}
