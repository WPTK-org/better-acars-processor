package app_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// finishedTrace is a trace of a message that went through with the given state.
func finishedTrace(state string) *core.Trace {
	trace := core.NewTrace()
	row := core.TraceRow{StepID: "s1", Kind: core.KindSend, Module: "WebHookReceiver", Result: core.ResultSent}
	switch state {
	case core.StateFailed:
		row.Result = core.ResultFailed
	case core.StateWaiting:
		row.Result = core.ResultWaiting
	}
	trace.Begin(core.TraceHead{Tail: "N00001", At: time.Now()}, []core.TraceRow{row})
	if state == core.StateWaiting {
		trace.Wait(0)
	}
	return trace
}

// A message that needs attention is still found after the ring of recent ones
// has let it go.
func TestHeldStaysFindable(t *testing.T) {
	store := app.NewRecordStore(time.Now())
	held := core.NewTrace()
	held.Begin(core.TraceHead{Tail: "N00001"}, []core.TraceRow{{StepID: "s1", Kind: core.KindSend, Module: "WebHookReceiver", Result: core.ResultFailed}})
	held.OnChange(store.Hook(1))
	(&core.SendRef{T: held, I: 0}).Result(core.ResultFailed, true)
	held.EndProcess(time.Millisecond, true)
	held.Hold()
	for i := range 300 {
		trace := finishedTrace(core.StateSent)
		trace.OnChange(store.Hook(1))
		trace.EndProcess(time.Duration(i), false)
	}
	id := held.Snapshot().ID
	rec, ok := store.Get(id)
	if id != "m1" || !ok || rec.Outcome.State != core.StateHeld {
		t.Fatalf("held record %q found %v: %+v", id, ok, rec.Outcome)
	}
	kept, attention := store.Kept()
	if kept != 201 || attention != 1 {
		t.Errorf("kept %d, attention %d, want 201 and 1", kept, attention)
	}
	if list := store.List(); len(list) != 201 || list[0].ID != "m301" || list[200].ID != "m1" {
		t.Errorf("%d listed, first %q, last %q", len(list), list[0].ID, list[len(list)-1].ID)
	}
	// A message long gone from both rings is not found.
	if _, ok := store.Get("m2"); ok {
		t.Error("m2 is still kept")
	}
	if _, ok := store.Get("m9999"); ok {
		t.Error("an id that was never made was found")
	}
}

// The ring of messages that need attention holds the newest 100.
func TestAttentionRingIsBounded(t *testing.T) {
	store := app.NewRecordStore(time.Now())
	for range 150 {
		trace := finishedTrace(core.StateFailed)
		trace.OnChange(store.Hook(1))
		trace.EndProcess(time.Millisecond, false)
	}
	for range 250 {
		trace := finishedTrace(core.StateSent)
		trace.OnChange(store.Hook(1))
		trace.EndProcess(time.Millisecond, false)
	}
	if kept, attention := store.Kept(); attention != 100 || kept != 300 {
		t.Errorf("kept %d, attention %d, want 300 and 100", kept, attention)
	}
	if _, ok := store.Get("m50"); ok {
		t.Error("the 50th failed message is kept")
	}
	if _, ok := store.Get("m51"); !ok {
		t.Error("the 51st failed message is not kept")
	}
}

// The total goes on across runs, and what is kept is never more than it.
func TestProcessedTotalCountsAcrossRuns(t *testing.T) {
	server := testutil.NewFakeServer(t)
	steps := webhookSteps(server.URL)
	testutil.UseConfig(t, config.Config{Steps: steps})
	store := app.NewRecordStore(time.Now())
	for run := 1; run <= 2; run++ {
		state := core.NewStore()
		p := app.NewPipeline(config.Active.Steps, state)
		p.Records, p.RunID = store, run
		for range 130 {
			m := testutil.DecodeACARS(t, traceLine)
			p.Process(core.NewItem(&m))
		}
		state.Close()
	}
	kept, _ := store.Kept()
	if total := store.ProcessedTotal(); total != 260 || uint64(kept) > total || kept != 200 {
		t.Errorf("total %d, kept %d", total, kept)
	}
	list := store.List()
	if list[0].RunID != 2 || list[len(list)-1].RunID != 1 {
		t.Errorf("run ids %d to %d", list[0].RunID, list[len(list)-1].RunID)
	}
	if store.HostStartedAt().IsZero() {
		t.Error("no host start")
	}
}

// The type and owner come from what the lookup annotators added, and a message
// that has none has none.
func TestRecordTypeOperator(t *testing.T) {
	store := app.NewRecordStore(time.Now())
	for name, tc := range map[string]struct {
		m             core.APMessage
		typ, operator string
	}{
		"tar1090":   {core.APMessage{"Tar1090Annotator.AircraftType": "B738", "Tar1090Annotator.AircraftOwnerOperator": "Made Up Air"}, "B738", "Made Up Air"},
		"providers": {core.APMessage{"ADSBProvidersAnnotator.AircraftType": "A320", "ADSBProvidersAnnotator.AircraftOwnerOperator": "Example Air\n\x07"}, "A320", "Example Air "},
		"neither":   {core.APMessage{}, "", ""},
	} {
		trace := finishedTrace(core.StateSent)
		trace.NoteAircraft(tc.m)
		trace.OnChange(store.Hook(1))
		trace.EndProcess(time.Millisecond, false)
		rec, _ := store.Get(trace.Snapshot().ID)
		if rec.Type != tc.typ || rec.Operator != tc.operator {
			t.Errorf("%s: type %q, operator %q", name, rec.Type, rec.Operator)
		}
	}
}

// The record is what the API says it is, field for field.
func TestRecordJSON(t *testing.T) {
	trace, records := process(t, webhookSteps(testutil.NewFakeServer(t).URL), traceLine)
	rec, _ := records.Get(trace.Snapshot().ID)
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range strings.Fields("id runId seq at processedAt source link freq level tail flight hex label sublabel blockId msgNo from station type operator text tookMs dist outcome trace") {
		if _, ok := fields[name]; !ok {
			t.Errorf("no %q in %s", name, data)
		}
	}
	if fields["id"] != "m1" || !strings.HasSuffix(fmt.Sprint(fields["at"]), "Z") || fields["tail"] != "N00001" {
		t.Errorf("record %s", data)
	}
	row := fields["trace"].([]any)[0].(map[string]any)
	for _, name := range []string{"stepId", "kind", "module", "result", "ms"} {
		if _, ok := row[name]; !ok {
			t.Errorf("no %q in row %v", name, row)
		}
	}
}

// A message that settles while other updates of it are running is counted by
// what it settled as, never by an earlier look at it.
func TestStepCountsMatchFinalRecordUnderRacingUpdates(t *testing.T) {
	testutil.ResetStats(t)
	store := app.NewRecordStore(time.Now())
	const messages = 200
	for range messages {
		trace := core.NewTrace()
		trace.OnChange(store.Hook(1))
		trace.Begin(core.TraceHead{Tail: "N00001", At: time.Now()}, []core.TraceRow{{StepID: "s1", Kind: core.KindSend, Module: "WebHookReceiver", Result: core.ResultNotReached}})
		ref := &core.SendRef{T: trace, I: 0}
		ref.Wait()
		trace.EndProcess(time.Millisecond, false)
		stop := make(chan struct{})
		var running sync.WaitGroup
		for range 3 {
			running.Add(1)
			go func() {
				defer running.Done()
				for {
					select {
					case <-stop:
						return
					default:
						store.Update(trace, 1)
					}
				}
			}()
		}
		ref.Result(core.ResultSent, false)
		ref.Done()
		close(stop)
		running.Wait()
	}
	if got := app.StepCounts.Snapshot()["s1"]; got.Sent != messages || got.Waiting != 0 || got.Reached != messages {
		t.Errorf("s1 = %+v, want %d sent and none waiting", got, messages)
	}
}

// A message whose record both rings have let go of before it settles is still
// counted, as what it settled as.
func TestStepCountsAfterRecordIsEvicted(t *testing.T) {
	testutil.ResetStats(t)
	store := app.NewRecordStore(time.Now())
	slow := finishedTrace(core.StateWaiting)
	slow.OnChange(store.Hook(1))
	slow.EndProcess(time.Millisecond, false)
	// More failed ones than the attention ring holds, and more messages than the recent one.
	for i := range 300 {
		state := core.StateSent
		if i < 150 {
			state = core.StateFailed
		}
		trace := finishedTrace(state)
		trace.OnChange(store.Hook(1))
		trace.EndProcess(time.Millisecond, false)
	}
	id := slow.Snapshot().ID
	if _, ok := store.Get(id); ok {
		t.Fatalf("%s is still kept, so the test shows nothing", id)
	}
	ref := &core.SendRef{T: slow, I: 0}
	ref.Result(core.ResultSent, false)
	ref.Done()
	got := app.StepCounts.Snapshot()["s1"]
	if got.Sent != 151 || got.Failed != 150 || got.Waiting != 0 || got.Reached != 301 {
		t.Errorf("s1 = %+v, want 151 sent, 150 failed and none waiting", got)
	}
	if store.ProcessedTotal() != 301 {
		t.Errorf("processed %d", store.ProcessedTotal())
	}
}

// A subscriber that does not keep up is told how many updates it missed.
func TestSubscriberCountsLostUpdates(t *testing.T) {
	store := app.NewRecordStore(time.Now())
	sub, stop := store.Subscribe()
	defer stop()
	for range 70 {
		trace := finishedTrace(core.StateSent)
		trace.OnChange(store.Hook(1))
		trace.EndProcess(time.Millisecond, false)
	}
	if sub.Lost() != 6 || len(sub.C()) != 64 {
		t.Errorf("lost %d, holding %d", sub.Lost(), len(sub.C()))
	}
}
