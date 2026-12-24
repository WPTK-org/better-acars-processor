package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// addRecord puts a made-up message that ended in state into the Host's records.
func addRecord(host *app.Host, tail, state string) {
	trace := core.NewTrace()
	row := core.TraceRow{StepID: "s1", Kind: core.KindSend, Module: "WebHookReceiver", Result: core.ResultSent}
	switch state {
	case core.StateFailed:
		row.Result = core.ResultFailed
	case core.StateWaiting:
		row.Result = core.ResultWaiting
	}
	trace.Begin(core.TraceHead{Tail: tail, At: time.Now(), Text: "MADE UP TEXT"}, []core.TraceRow{row})
	if state == core.StateWaiting {
		trace.Wait(0)
	}
	trace.OnChange(host.Records().Hook(1))
	trace.EndProcess(time.Millisecond, false)
}

// The names a record, a trace row and the messages answer are written with are
// fixed by the contract, and the page is built on them.
func TestMessagesShape(t *testing.T) {
	wantNames(t, "MessagesView", jsonNames(reflect.TypeFor[app.MessagesView](), ""), []string{
		"kept", "keptAttention", "attentionCap", "total", "since", "preview", "messages",
		"messages[].id", "messages[].runId", "messages[].seq", "messages[].at", "messages[].processedAt",
		"messages[].source", "messages[].link", "messages[].freq", "messages[].level",
		"messages[].tail", "messages[].flight", "messages[].hex", "messages[].label", "messages[].sublabel",
		"messages[].blockId", "messages[].msgNo", "messages[].from", "messages[].station", "messages[].type", "messages[].operator",
		"messages[].text", "messages[].tookMs", "messages[].dist",
		"messages[].outcome", "messages[].outcome.state", "messages[].outcome.stepId", "messages[].outcome.option",
		"messages[].outcome.detail", "messages[].outcome.unchecked",
		"messages[].trace", "messages[].trace[].stepId", "messages[].trace[].kind", "messages[].trace[].module",
		"messages[].trace[].result", "messages[].trace[].ms", "messages[].trace[].option", "messages[].trace[].detail",
		"messages[].trace[].inverted", "messages[].trace[].unchecked", "messages[].trace[].rescued", "messages[].trace[].skipped",
		"messages[].trace[].fields", "messages[].trace[].links", "messages[].trace[].receiver",
		"messages[].trace[].tries", "messages[].trace[].tries[].at", "messages[].trace[].tries[].ms", "messages[].trace[].tries[].ok",
		"messages[].trace[].tries[].status", "messages[].trace[].tries[].error", "messages[].trace[].tries[].cause", "messages[].trace[].tries[].retryAfter",
		// What the draft does with the message, from the preview.
		"messages[].change", "messages[].draft", "messages[].draft.outcome", "messages[].draft.outcome.state",
		"messages[].draft.outcome.stepId", "messages[].draft.outcome.option", "messages[].draft.outcome.detail",
		"messages[].draft.outcome.unchecked", "messages[].draft.trace", "messages[].draft.trace[].stepId",
		"messages[].draft.trace[].kind", "messages[].draft.trace[].module", "messages[].draft.trace[].result",
		"messages[].draft.trace[].ms", "messages[].draft.trace[].option", "messages[].draft.trace[].detail",
		"messages[].draft.trace[].inverted", "messages[].draft.trace[].unchecked", "messages[].draft.trace[].rescued",
		"messages[].draft.trace[].skipped", "messages[].draft.trace[].fields", "messages[].draft.trace[].links",
		"messages[].draft.trace[].receiver", "messages[].draft.trace[].tries", "messages[].draft.trace[].tries[].at",
		"messages[].draft.trace[].tries[].ms", "messages[].draft.trace[].tries[].ok", "messages[].draft.trace[].tries[].status",
		"messages[].draft.trace[].tries[].error", "messages[].draft.trace[].tries[].cause", "messages[].draft.trace[].tries[].retryAfter",
	})
}

// The newest message is first, and one that needs attention stays after the
// recent ones have let it go.
func TestMessagesNewestFirstWithAttention(t *testing.T) {
	host := servedHost(t, false)
	var view app.MessagesView
	getJSON(t, host, "/api/messages", &view)
	if view.Messages == nil || len(view.Messages) != 0 || view.Kept != 0 || view.AttentionCap != 100 {
		t.Errorf("empty: %+v", view)
	}
	var raw map[string]json.RawMessage
	getJSON(t, host, "/api/messages", &raw)
	if string(raw["messages"]) != "[]" || string(raw["preview"]) != "null" {
		t.Errorf("an empty list is [], and there is no preview: %s %s", raw["messages"], raw["preview"])
	}

	addRecord(host, "N00001", core.StateFailed)
	for i := range 250 {
		addRecord(host, fmt.Sprintf("N%05d", i+2), core.StateSent)
	}
	addRecord(host, "N90001", core.StateWaiting)
	getJSON(t, host, "/api/messages", &view)
	// 200 recent, of which the waiting one is also an attention record, and the
	// failed one that the recent ones have let go.
	if view.Kept != 201 || view.KeptAttention != 2 || view.Total != 252 || len(view.Messages) != 201 {
		t.Fatalf("kept %d attention %d total %d listed %d", view.Kept, view.KeptAttention, view.Total, len(view.Messages))
	}
	if view.Messages[0].Tail != "N90001" || view.Messages[0].Outcome.State != core.StateWaiting {
		t.Errorf("newest first: %+v", view.Messages[0])
	}
	if last := view.Messages[200]; last.Tail != "N00001" || last.Outcome.State != core.StateFailed || last.ID != "m1" {
		t.Errorf("the failed one comes last: %+v", last)
	}
	if view.Kept > int(view.Total) || view.Since.IsZero() || !view.Since.Equal(host.Status().HostStartedAt) {
		t.Errorf("since %v", view.Since)
	}
}

// Kept is never more than the total of the Host, also after the run restarted:
// the records outlive a run, and each says which run made it.
func TestMessagesTotalAtLeastKeptAfterRestart(t *testing.T) {
	useProgramGlobals(t)
	host := servedHost(t, false)
	ingest := func(from, n int) {
		t.Helper()
		q := host.Run().Queue
		for i := range n {
			line := fmt.Sprintf(`{"tail":"N%05d","block_id":"%d","label":"80","timestamp":1800000000,"text":"MADE UP %d"}`, from+i, from+i, from+i)
			app.Ingest("test", "", []byte(line), q, q.Add)
		}
	}
	cfg := []byte("ACARSProcessorSettings: {LogLevel: warn}\nSteps: []\n")
	if err := host.Start(context.Background(), cfg, t.TempDir(), "first.yaml"); err != nil {
		t.Fatal(err)
	}
	ingest(1, 3)
	waitFor(t, "three records", func() bool { return host.Messages().Kept == 3 })
	host.Stop()
	if err := host.Start(context.Background(), cfg, t.TempDir(), "second.yaml"); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	// Kept, with the run stopped and started again.
	if view := host.Messages(); view.Kept != 3 || view.Total != 3 {
		t.Errorf("after the restart: kept %d of %d", view.Kept, view.Total)
	}
	ingest(10, 2)
	waitFor(t, "five records", func() bool { return host.Messages().Kept == 5 })
	var view app.MessagesView
	getJSON(t, host, "/api/messages", &view)
	if view.Total < uint64(view.Kept) || view.Total != 5 {
		t.Errorf("total %d, kept %d", view.Total, view.Kept)
	}
	runs := map[int]int{}
	for _, m := range view.Messages {
		runs[m.RunID]++
	}
	if runs[1] != 3 || runs[2] != 2 {
		t.Errorf("records by run: %v", runs)
	}
	var status app.Status
	getJSON(t, host, "/api/status", &status)
	if status.Run.ID != 2 {
		t.Errorf("run id %d", status.Run.ID)
	}
	// What each run counted in its steps is under its own ids, and the second run
	// counts from zero.
	if status.Counts.Processed != 2 {
		t.Errorf("the second run processed %d, want 2", status.Counts.Processed)
	}
}

// An id is m and a number. Anything else is not a route.
func TestMessageIDStrict(t *testing.T) {
	host := servedHost(t, false)
	addRecord(host, "N00001", core.StateSent)
	status := func(path string) (int, string) {
		t.Helper()
		resp, err := http.DefaultClient.Do(signedGet(t, host, path))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		code, _ := body["error"].(string)
		return resp.StatusCode, code
	}
	if code, _ := status("/api/messages/m1"); code != 200 {
		t.Errorf("m1: %d", code)
	}
	// Well made, not kept.
	if code, name := status("/api/messages/m2"); code != 404 || name != "not_kept" {
		t.Errorf("m2: %d %q", code, name)
	}
	for _, id := range []string{"x1", "m", "M1", "m-1", "m+1", "m1x", "1", "m1234567890123456789", "m%2e", "m1%00", "m1;x", "m 1"} {
		if code, name := status("/api/messages/" + id); code != 404 || name != "not_found" {
			t.Errorf("%q: %d %q", id, code, name)
		}
	}
	// Not the route at all, so the mux answers.
	for _, id := range []string{"m1/", "m1/x", ".."} {
		if code, _ := status("/api/messages/" + id); code != 404 {
			t.Errorf("%q: %d", id, code)
		}
	}
	// A spelling that a loose parser would read as m1 is not m1.
	for _, id := range []string{"m01", "m001", "m0"} {
		if code, name := status("/api/messages/" + id); code != 404 || name != "not_kept" {
			t.Errorf("%q: %d %q", id, code, name)
		}
	}
	// Up to 18 digits is well made.
	if code, name := status("/api/messages/m123456789012345678"); code != 404 || name != "not_kept" {
		t.Errorf("18 digits: %d %q", code, name)
	}
	if resp, err := http.DefaultClient.Do(signedGet(t, host, "/events")); err != nil || resp.StatusCode != 404 {
		t.Errorf("/events: %v %v", resp, err)
	} else {
		_ = resp.Body.Close()
	}
}

// What the annotators looked up about a route is not in a record, as it is not
// in what a public receiver gets.
func TestRecordHasNoRoute(t *testing.T) {
	host := servedHost(t, false)
	trace := core.NewTrace()
	trace.Begin(core.TraceHead{Tail: "N00001"}, []core.TraceRow{
		{StepID: "s1", Kind: core.KindAnnotate, Module: "ADSBdbAnnotator", Result: core.ResultAdded, Fields: [][2]string{
			{"ADSBdbAnnotator.Route.Destination.ICAOCode", "KAAA"}, {"ADSBdbAnnotator.Route.Callsign", "XX1"}, {"ADSBdbAnnotator.Credit", "kept"},
		}},
		{StepID: "s1", Kind: core.KindAnnotate, Module: "AirframesAnnotator", Result: core.ResultAdded, Fields: [][2]string{
			{"AirframesAnnotator.Destination", "KBBB"}, {"AirframesAnnotator.Origin", "KCCC"}, {"AirframesAnnotator.TypeCode", "C680"},
		}},
		{StepID: "s1", Kind: core.KindAnnotate, Module: "WeatherAnnotator", Result: core.ResultAdded, Fields: [][2]string{
			{"WeatherAnnotator.Station", "KAAA"}, {"WeatherAnnotator.Source", "ADSBdb route"},
		}},
	})
	trace.OnChange(host.Records().Hook(1))
	trace.EndProcess(time.Millisecond, false)
	var view app.MessagesView
	getJSON(t, host, "/api/messages", &view)
	body, _ := json.Marshal(view)
	for _, gone := range []string{"Route.", "KAAA", "KBBB", "KCCC", "XX1", "WeatherAnnotator."} {
		if strings.Contains(string(body), gone) {
			t.Errorf("a record has %q: %s", gone, body)
		}
	}
	for _, kept := range []string{"ADSBdbAnnotator.Credit", "C680"} {
		if !strings.Contains(string(body), kept) {
			t.Errorf("a record lost %q: %s", kept, body)
		}
	}
	// The weather of the aircraft's own message stays.
	own := core.NewTrace()
	own.Begin(core.TraceHead{Tail: "N00002"}, []core.TraceRow{{StepID: "s1", Kind: core.KindAnnotate, Module: "WeatherAnnotator", Result: core.ResultAdded,
		Fields: [][2]string{{"WeatherAnnotator.Station", "KDDD"}, {"WeatherAnnotator.Source", "message"}}}})
	own.OnChange(host.Records().Hook(1))
	own.EndProcess(time.Millisecond, false)
	rec, ok := host.Records().Get("m2")
	if !ok || len(rec.Trace[0].Fields) != 2 {
		t.Errorf("the weather of the message: %v %+v", ok, rec.Trace)
	}
	// A link that a removed field held is removed with it, and another stays.
	linked := core.NewTrace()
	linked.Begin(core.TraceHead{Tail: "N00004"}, []core.TraceRow{{StepID: "s1", Kind: core.KindAnnotate, Module: "AirframesAnnotator", Result: core.ResultAdded,
		Fields: [][2]string{{"AirframesAnnotator.Instruction", "https://route.example/clearance"}, {"AirframesAnnotator.TypeCode", "https://type.example/c680"}},
		Links:  []string{"https://route.example/clearance", "https://type.example/c680"}}})
	linked.OnChange(host.Records().Hook(1))
	linked.EndProcess(time.Millisecond, false)
	if rec, ok := host.Records().Get("m3"); !ok || !reflect.DeepEqual(rec.Trace[0].Links, []string{"https://type.example/c680"}) {
		t.Errorf("links of a record: %v %+v", ok, rec.Trace)
	}
	// A trace whose weather fields lack the Source field (a SelectedFields took
	// it out) is taken to be from the route when an adsbdb step could have made it.
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{{Annotate: annotators.AnnotateStep{ADSBdb: annotators.ADSBdbAnnotator{Enabled: true}}}}})
	nosource := core.NewTrace()
	nosource.Begin(core.TraceHead{Tail: "N00003"}, []core.TraceRow{{StepID: "s1", Kind: core.KindAnnotate, Module: "WeatherAnnotator", Result: core.ResultAdded,
		Fields: [][2]string{{"WeatherAnnotator.Station", "KEEE"}, {"WeatherAnnotator.METAR", "KEEE 1"}}}})
	nosource.OnChange(host.Records().Hook(1))
	nosource.EndProcess(time.Millisecond, false)
	if rec, ok := host.Records().Get("m4"); !ok || len(rec.Trace[0].Fields) != 0 {
		t.Errorf("weather with no source: %v %+v", ok, rec.Trace)
	}
	// A link that a removed field held stays when a kept field holds the same value.
	same := core.NewTrace()
	same.Begin(core.TraceHead{Tail: "N00005"}, []core.TraceRow{{StepID: "s1", Kind: core.KindAnnotate, Module: "AirframesAnnotator", Result: core.ResultAdded,
		Fields: [][2]string{{"AirframesAnnotator.Instruction", "https://shared.example/x"}, {"AirframesAnnotator.TypeCode", "https://shared.example/x"}},
		Links:  []string{"https://shared.example/x"}}})
	same.OnChange(host.Records().Hook(1))
	same.EndProcess(time.Millisecond, false)
	if rec, ok := host.Records().Get("m5"); !ok || !reflect.DeepEqual(rec.Trace[0].Links, []string{"https://shared.example/x"}) {
		t.Errorf("a link a kept field also holds: %v %+v", ok, rec.Trace)
	}
}

// The list stays small when a feed sends lines of nearly a megabyte, in any field,
// and of a character that JSON writes as six.
func TestMessagesListOfHugeMessages(t *testing.T) {
	const long, lines = 900_000, 20
	for name, line := range map[string]string{
		"text":            `{"timestamp":1600000000,"label":"H1","tail":"N00001","text":"` + strings.Repeat("A", long) + `"}`,
		"tail":            `{"timestamp":1600000000,"label":"H1","tail":"` + strings.Repeat("N", long) + `","msgno":"M01A","text":"MADE UP"}`,
		"text of escapes": `{"timestamp":1600000000,"label":"H1","tail":"N00001","text":"` + strings.Repeat("<", long) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newReplayEnv(t, replayConfig, nil)
			testutil.UseConfig(t, config.Config{})
			p := app.NewPipeline(nil, core.NewStore())
			p.Records = r.e.host.Records()
			for range lines {
				message, err := app.DecodeLine([]byte(line))
				if err != nil {
					t.Fatal(err)
				}
				p.Process(core.NewItem(message))
			}
			w := r.do("GET", "/api/messages", "")
			if n := w.Body.Len(); w.Code != http.StatusOK || n > lines*60_000 {
				t.Errorf("status %d, %d bytes for %d messages", w.Code, n, lines)
			}
		})
	}
}
