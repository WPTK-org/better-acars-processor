package app_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// A panic on one message must not stop the worker, and the row is marked
// processed so it cannot panic again at every start (R3).
func TestPanicOnOneMessage(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	queue := make(chan core.APMessageQeueueItem, 2)
	for _, text := range []string{"PANIC", "FINE"} {
		m := core.ACARSMessage{MessageText: text}
		if err := core.DB.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
		queue <- core.APMessageQeueueItem{Message: &m, SavedIn: core.OpenedDatabase()}
	}
	runWorkers(t, queue, func(item core.APMessageQeueueItem) bool {
		if item.Message.Summary().Text == "PANIC" {
			panic("made up")
		}
		return false
	})
	waitProcessed(t, 2, 0)
}

// A stop fails the sends in flight, so a message being processed then stays
// saved for the next start, and no further message is taken.
func TestShutdownLeavesMessagesUnprocessed(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	stop := testutil.UseShutdownContext(t)
	queue := make(chan core.APMessageQeueueItem, 2)
	for _, text := range []string{"IN FLIGHT", "WAITING"} {
		m := core.ACARSMessage{MessageText: text}
		if err := core.DB.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
		queue <- core.APMessageQeueueItem{Message: &m, SavedIn: core.OpenedDatabase()}
	}
	close(queue)
	var taken []string
	app.Work(context.Background(), queue, func(item core.APMessageQeueueItem) bool {
		taken = append(taken, item.Message.Summary().Text)
		stop() // the send is cancelled
		return true
	})
	if len(taken) != 1 {
		t.Errorf("took %q, want only the first message", taken)
	}
	var processed int64
	core.DB.Model(&core.ACARSMessage{}).Where("processed = ?", true).Count(&processed)
	if processed != 0 {
		t.Errorf("%d messages marked processed, want 0", processed)
	}
}

// A stop that comes while the start is still going waits for it, then shuts
// down what it started, so nothing runs on after Run has returned.
func TestRunShutsDownSlowStart(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	release := make(chan struct{})
	var shutDown atomic.Bool
	done := make(chan error, 1)
	go func() {
		done <- app.Run(ctx, func() (func(), error) {
			<-release
			return func() { shutDown.Store(true) }, nil
		})
	}()
	stop()
	select {
	case err := <-done:
		t.Fatalf("Run returned while the start was still going: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the start finished")
	}
	if !shutDown.Load() {
		t.Error("what the start started was not shut down before Run returned")
	}
}

// A start that returns the cancel error because of the stop is a clean stop.
func TestRunStopDuringStartIsClean(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- app.Run(ctx, func() (func(), error) {
			<-release
			return nil, ctx.Err()
		})
	}()
	stop()
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return")
	}
}

func TestRunReportsAFailedStart(t *testing.T) {
	failed := errors.New("made up")
	if err := app.Run(context.Background(), func() (func(), error) { return nil, failed }); !errors.Is(err, failed) {
		t.Errorf("error = %v", err)
	}
}

// Marking a message writes a zero too, records when processing started, and a
// database that refuses the write is logged.
func TestMarkProcessedWritesEveryValue(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	m := core.ACARSMessage{MessageText: "made up", SendAttempts: 2}
	if err := core.DB.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	queue := make(chan core.APMessageQeueueItem, 1)
	m.SendAttempts = 0
	queue <- core.APMessageQeueueItem{Message: &m, SavedIn: core.OpenedDatabase()}
	close(queue)
	app.Work(context.Background(), queue, func(core.APMessageQeueueItem) bool { return false })
	var got core.ACARSMessage
	if err := core.DB.First(&got, m.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.SendAttempts != 0 || !got.Processed {
		t.Errorf("attempts %d, processed %t", got.SendAttempts, got.Processed)
	}
	if got.ProcessingStartedAt == nil || got.ProcessingFinishedAt == nil || got.ProcessingFinishedAt.Before(*got.ProcessingStartedAt) {
		t.Errorf("started %s, finished %s", got.ProcessingStartedAt, got.ProcessingFinishedAt)
	}

	logs := testutil.CaptureLogs(t)
	if err := core.DB.Migrator().DropTable(&core.ACARSMessage{}); err != nil {
		t.Fatal(err)
	}
	app.MarkProcessed(core.APMessageQeueueItem{Message: &m, SavedIn: core.OpenedDatabase()})
	if !strings.Contains(logs.String(), "unable to update") {
		t.Errorf("nothing logged: %q", logs.String())
	}
}

// runWorkers starts the workers and, when the test ends, waits for them to exit,
// so that none is left reading what the next test replaces.
func runWorkers(t *testing.T, queue chan core.APMessageQeueueItem, process app.Processor) {
	t.Helper()
	running := new(sync.WaitGroup)
	app.StartWorkers(context.Background(), running, queue, process)
	t.Cleanup(func() {
		close(queue)
		running.Wait()
	})
}

// The age in the log is left out for a message without a time.
func TestIngestedAgo(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	now := time.UnixMilli(1750000002750)
	for name, tc := range map[string]struct {
		m    core.APMessage
		want string
	}{
		"milliseconds": {core.APMessage{core.ACARSProcessorPrefix + "UnixTimestampMs": int64(1750000000250)}, " and was ingested 2.50 seconds ago"},
		"seconds only": {core.APMessage{core.ACARSProcessorPrefix + "UnixTimestamp": int64(1750000000)}, " and was ingested 2.75 seconds ago"},
		"clock ahead":  {core.APMessage{core.ACARSProcessorPrefix + "UnixTimestampMs": int64(1750000003310)}, " and was ingested 0.00 seconds ago (its time is 0.56 seconds ahead of this clock)"},
		"barely ahead": {core.APMessage{core.ACARSProcessorPrefix + "UnixTimestampMs": int64(1750000002752)}, " and was ingested 0.00 seconds ago"},
		"no time":      {core.APMessage{core.ACARSProcessorPrefix + "UnixTimestamp": int64(0)}, ""},
	} {
		if got := core.IngestedAgo(tc.m, now); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// A message that no filter stopped is not said to have finished in a step after
// the last one.
func TestFinishedMessageLog(t *testing.T) {
	step := config.ProcessingStep{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{Labels: []string{"H1"}}}}
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{step, step}})
	logs := testutil.CaptureLogs(t)
	for label, want := range map[string]string{
		"H1": "finished after all 2 steps",
		"Q0": "filtered in step 1 by BuiltinFilter",
	} {
		logs.Reset()
		app.NewPipeline(config.Active.Steps, core.NewStore()).Process(core.APMessageQeueueItem{APMessage: core.APMessage{core.ACARSProcessorPrefix + "Label": label}})
		if got := strings.ReplaceAll(logs.String(), `\"`, `"`); !strings.Contains(got, want) {
			t.Errorf("label %s: log lacks %q: %s", label, want, got)
		}
	}
}

const traceLine = `{"timestamp":1760000000,"label":"H1","tail":"N00001","text":"MADE UP ONE"}`

// process runs one made-up message through steps, with the records kept in a store.
func process(t *testing.T, steps []config.ProcessingStep, line string) (*core.Trace, *app.RecordStore) {
	t.Helper()
	testutil.UseConfig(t, config.Config{Steps: steps})
	state := core.NewStore()
	t.Cleanup(state.Close)
	m := testutil.DecodeACARS(t, line)
	item := core.NewItem(&m)
	p := app.NewPipeline(config.Active.Steps, state)
	p.Records = app.NewRecordStore(time.Now())
	p.Process(item)
	return item.Trace, p.Records
}

// Each block of each step has a row, in order, with its step's id.
func TestTraceRowsPerBlock(t *testing.T) {
	server := testutil.NewFakeServer(t)
	// A quick message takes no time at all by a coarse clock, so this one waits
	// until the clock has moved.
	server.Respond = func(http.ResponseWriter, *http.Request) {
		for start := time.Now(); time.Since(start) < time.Millisecond; {
			runtime.Gosched()
		}
	}
	steps := []config.ProcessingStep{
		{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{TailCode: "N00001"}, Cooldown: filters.CooldownFilter{Seconds: 60}},
			Annotate: annotators.AnnotateStep{Label: annotators.LabelAnnotator{Enabled: true}}},
		{Redact: receivers.RedactStep{Enabled: true},
			Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: server.URL, PayloadGoTemplate: "x"}}},
	}
	steps[0].Filter.InitMemory()
	trace, _ := process(t, steps, traceLine)
	got := trace.Snapshot()
	want := []struct{ step, kind, module, result string }{
		{"s1", core.KindFilter, "BuiltinFilter", core.ResultPassed},
		{"s1", core.KindFilter, "CooldownFilter", core.ResultPassed},
		{"s1", core.KindAnnotate, "LabelAnnotator", core.ResultAdded},
		{"s2", core.KindRedact, "Redact", core.ResultApplied},
		{"s2", core.KindSend, "WebHookReceiver", core.ResultSent},
	}
	if len(got.Rows) != len(want) {
		t.Fatalf("rows %+v", got.Rows)
	}
	for i, w := range want {
		r := got.Rows[i]
		if r.StepID != w.step || r.Kind != w.kind || r.Module != w.module || r.Result != w.result || r.Ms == nil {
			t.Errorf("row %d: %+v, want %+v", i, r, w)
		}
	}
	if got.State != core.StateSent || got.Head.Tail != "N00001" || got.Head.Link != "ACARS" || got.Head.Label != "H1" || got.Head.Text != "MADE UP ONE" || got.TookMs < 1 {
		t.Errorf("state %q, head %+v, took %v", got.State, got.Head, got.TookMs)
	}
}

// What a filter stopped has a row each for the steps it never reached.
func TestTraceNotReachedAfterFilter(t *testing.T) {
	server := testutil.NewFakeServer(t)
	steps := []config.ProcessingStep{
		{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{Labels: []string{"H1"}, TailCode: "N00002"}}},
		{Annotate: annotators.AnnotateStep{Label: annotators.LabelAnnotator{Enabled: true}},
			Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: server.URL, PayloadGoTemplate: "x"}}},
	}
	trace, records := process(t, steps, traceLine)
	got := trace.Snapshot()
	if got.State != core.StateFiltered || got.StepID != "s1" || got.Option != "TailCode" || len(got.Rows) != 3 {
		t.Fatalf("state %q, step %q, option %q, rows %+v", got.State, got.StepID, got.Option, got.Rows)
	}
	if r := got.Rows[0]; r.Result != core.ResultFiltered || r.Ms == nil {
		t.Errorf("filter row %+v", r)
	}
	for _, r := range got.Rows[1:] {
		if r.Result != core.ResultNotReached || r.Ms != nil || r.StepID != "s2" {
			t.Errorf("row %+v", r)
		}
	}
	if n := len(server.All()); n != 0 {
		t.Errorf("%d requests", n)
	}
	if rec, ok := records.Get("m1"); !ok || rec.Outcome.State != core.StateFiltered || rec.Outcome.Option != "TailCode" {
		t.Errorf("record %+v", rec.Outcome)
	}
}

// The counts of a step are made from the traces, a message at a time.
func TestStepCountsFromTraces(t *testing.T) {
	server := testutil.NewFakeServer(t)
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{
		{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{TailCode: "N00001"}}},
		{Annotate: annotators.AnnotateStep{Label: annotators.LabelAnnotator{Enabled: true}},
			Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: server.URL, PayloadGoTemplate: "x"}}},
	}})
	testutil.ResetStats(t)
	state := core.NewStore()
	defer state.Close()
	p := app.NewPipeline(config.Active.Steps, state)
	p.Records = app.NewRecordStore(time.Now())
	for _, line := range []string{
		traceLine,
		`{"timestamp":1760000001,"label":"H1","tail":"N00002","text":"MADE UP TWO"}`,
		`{"timestamp":1760000002,"label":"H1","tail":"N00001","text":"MADE UP THREE"}`,
	} {
		m := testutil.DecodeACARS(t, line)
		p.Process(core.NewItem(&m))
	}
	got := app.StepCounts.Snapshot()
	if want := (app.StepCount{Reached: 3, Filtered: 1, Passed: 2}); got["s1"] != want {
		t.Errorf("s1 = %+v, want %+v", got["s1"], want)
	}
	if want := (app.StepCount{Reached: 2, Added: 2, Sent: 2, Tries: 2}); got["s2"] != want {
		t.Errorf("s2 = %+v, want %+v", got["s2"], want)
	}
	// What the traces say is what is counted.
	var filtered, sent int
	for _, rec := range p.Records.List() {
		for _, row := range rec.Trace {
			filtered += map[bool]int{true: 1}[row.Result == core.ResultFiltered]
			sent += map[bool]int{true: 1}[row.Result == core.ResultSent]
		}
	}
	if uint64(filtered) != got["s1"].Filtered || uint64(sent) != got["s2"].Sent {
		t.Errorf("traces say %d filtered, %d sent", filtered, sent)
	}
	app.ResetRunCounters()
	if n := len(app.StepCounts.Snapshot()); n != 0 {
		t.Errorf("%d steps counted after a reset", n)
	}
}

func webhookSteps(url string) []config.ProcessingStep {
	return []config.ProcessingStep{{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: url, PayloadGoTemplate: "x"}}}}
}

// A panic in a step still ends the trace, so it is stored and counted like the
// others, and what the page says agrees with Panics.
func TestPanicSettlesAndCountsTrace(t *testing.T) {
	// A nil store makes the send panic before any try, and a nil file in the
	// store does it inside the receiver. The test fails, not skips, when
	// nothing panics.
	path := filepath.Join(t.TempDir(), "out.jsonl")
	noFile := core.NewStore()
	core.Keep(noFile, receivers.JSONLinesKey(path), func() *receivers.JSONLinesFile { return nil })
	for name, c := range map[string]struct {
		store   *core.Store
		wantTry bool
	}{
		"before any send try":  {nil, false},
		"with a send try open": {noFile, true},
	} {
		t.Run(name, func(t *testing.T) {
			// No photo lookup, which would come before the try.
			testutil.UseConfig(t, config.Config{
				Steps:                  []config.ProcessingStep{{Send: receivers.ReceiverStep{JSONLines: receivers.JSONLinesReceiver{Path: path}}}},
				ACARSProcessorSettings: core.ACARSProcessorSettings{PhotoLookup: new(false)},
			})
			testutil.ResetStats(t)
			p := app.NewPipeline(config.Active.Steps, c.store)
			p.Records = app.NewRecordStore(time.Now())
			m := testutil.DecodeACARS(t, traceLine)
			item := core.NewItem(&m)
			var panicked bool
			func() {
				defer func() { panicked = recover() != nil }()
				p.Process(item)
			}()
			if !panicked {
				t.Fatal("the step did not panic, so nothing was tested: pick another way to make it panic")
			}
			got := item.Trace.Snapshot()
			if !item.Trace.Settled() {
				t.Error("the trace of a message that panicked is not settled")
			}
			if n := len(p.Records.List()); n != 1 || p.Records.ProcessedTotal() != 1 {
				t.Errorf("%d records, %d processed", n, p.Records.ProcessedTotal())
			}
			if _, counted := app.StepCounts.Snapshot()["s1"]; !counted {
				t.Errorf("the message was not counted at s1: %v", app.StepCounts.Snapshot())
			}
			send := got.Rows[len(got.Rows)-1]
			if c.wantTry && (len(send.Tries) != 1 || send.Tries[0].OK || send.Result != core.ResultFailed || got.State != core.StateFailed) {
				t.Errorf("send row %+v, state %q: a try that was open is closed as failed", send, got.State)
			}
			if !c.wantTry && len(send.Tries) != 0 {
				t.Errorf("send row %+v", send)
			}
		})
	}
}

// A message dry-run with two receivers has a wouldsend row for each, in order,
// and nothing is sent.
func TestDryRunRowsForSeveralReceivers(t *testing.T) {
	server := testutil.NewFakeServer(t)
	steps := []config.ProcessingStep{{Send: receivers.ReceiverStep{
		Discord: receivers.DiscordReceiver{URL: server.URL},
		Webhook: receivers.WebHookReceiver{URL: server.URL, PayloadGoTemplate: "x"},
	}}}
	testutil.UseConfig(t, config.Config{Steps: steps})
	p := app.NewPipeline(config.Active.Steps, core.NewStore())
	p.NoSend = true
	m := testutil.DecodeACARS(t, traceLine)
	item := core.NewItem(&m)
	p.Process(item)
	got := item.Trace.Snapshot()
	if len(got.Rows) != 2 || got.State != core.StateWouldSend {
		t.Fatalf("state %q, rows %+v", got.State, got.Rows)
	}
	for i, module := range []string{"DiscordReceiver", "WebHookReceiver"} {
		if r := got.Rows[i]; r.Module != module || r.Result != core.ResultWouldSend {
			t.Errorf("row %d: %+v", i, r)
		}
	}
	if n := len(server.All()); n != 0 {
		t.Errorf("%d requests", n)
	}
}

// The filters of a step left out by SkipRemainingFilters say so, and are not
// counted as reached.
func TestSkippedFilterRows(t *testing.T) {
	p := core.ACARSProcessorPrefix
	testutil.UseConfig(t, config.Config{})
	testutil.ResetStats(t)
	steps := []config.ProcessingStep{
		{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{AboveDistanceNm: 5}, SkipRemainingFilters: true}},
		{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{Labels: []string{"H1"}}}},
	}
	pipe := app.NewPipeline(steps, core.NewStore())
	pipe.Records = app.NewRecordStore(time.Now())
	item := core.APMessageQeueueItem{APMessage: core.APMessage{p + "Label": "SA", p + "AircraftDistanceNm": 9.0}}
	pipe.Process(item)
	rec, ok := pipe.Records.Get("m1")
	if !ok || len(rec.Trace) != 2 || rec.Trace[0].Skipped || !rec.Trace[1].Skipped {
		t.Fatalf("rows %+v", rec.Trace)
	}
	if got := app.StepCounts.Snapshot()["s2"]; got.Reached != 0 || got.Passed != 0 {
		t.Errorf("s2 = %+v, want nothing counted", got)
	}
}

// Work says a send is held when it can be tried at the next start, and the
// counts follow.
func TestWorkHoldsFailedSend(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.ResetStats(t)
	testutil.OpenDB(t, filepath.Join(t.TempDir(), "held.db"))
	if err := core.DB.AutoMigrate(core.ACARSMessage{}, core.VDLM2Message{}); err != nil {
		t.Fatal(err)
	}
	m := core.ACARSMessage{MessageText: "MADE UP"}
	if err := core.DB.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	records := app.NewRecordStore(time.Now())
	trace := core.NewTrace()
	trace.OnChange(records.Hook(1))
	queue := make(chan core.APMessageQeueueItem, 1)
	queue <- core.APMessageQeueueItem{Message: &m, SavedIn: core.OpenedDatabase(), Trace: trace}
	close(queue)
	app.Work(context.Background(), queue, func(item core.APMessageQeueueItem) bool {
		item.Trace.Begin(core.TraceHead{Tail: "N00001"}, []core.TraceRow{{StepID: "s1", Kind: core.KindSend, Module: "WebHookReceiver", Result: core.ResultNotReached}})
		(&core.SendRef{T: item.Trace, I: 0}).Result(core.ResultFailed, true)
		item.Trace.EndProcess(time.Millisecond, true)
		return true
	})
	got := trace.Snapshot()
	if got.State != core.StateHeld || !trace.Settled() {
		t.Fatalf("state %q, settled %v", got.State, trace.Settled())
	}
	if c := app.StepCounts.Snapshot()["s1"]; c.Held != 1 || c.Failed != 0 || c.Reached != 1 {
		t.Errorf("s1 = %+v", c)
	}
}
