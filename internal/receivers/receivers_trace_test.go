package receivers_test

import (
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

const traceLine = `{"timestamp":1760000000,"label":"H1","tail":"N00001","text":"MADE UP ONE"}`

// traced runs one made-up message through the steps and returns its trace.
func traced(t *testing.T, steps []config.ProcessingStep, tune func(*core.Store)) (*core.Trace, *app.RecordStore) {
	t.Helper()
	testutil.UseConfig(t, config.Config{Steps: steps})
	state := core.NewStore()
	t.Cleanup(state.Close)
	if tune != nil {
		tune(state)
	}
	m := testutil.DecodeACARS(t, traceLine)
	item := core.NewItem(&m)
	p := app.NewPipeline(config.Active.Steps, state)
	p.Records = app.NewRecordStore(time.Now())
	p.Process(item)
	return item.Trace, p.Records
}

func webhookTo(url string) []config.ProcessingStep {
	return []config.ProcessingStep{{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: url, PayloadGoTemplate: "x"}}}}
}

// A rate limit and then success are two tries, each with its status and time.
func TestSendTriesRecorded(t *testing.T) {
	testutil.NoRetryWait(t)
	var calls atomic.Int32
	server := testutil.NewFakeServer(t)
	server.Respond = func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}
	trace, _ := traced(t, webhookTo(server.URL), nil)
	got := trace.Snapshot()
	row := got.Rows[0]
	if row.Kind != core.KindSend || row.Result != core.ResultSent || row.Receiver != "Webhook" || len(row.Tries) != 2 || row.Ms == nil {
		t.Fatalf("row %+v", row)
	}
	first, second := row.Tries[0], row.Tries[1]
	if first.OK || first.Status != http.StatusTooManyRequests || first.Error == "" || first.Ms < 0 || first.At.IsZero() {
		t.Errorf("first try %+v", first)
	}
	if !second.OK || second.Status != http.StatusOK || second.Error != "" || second.At.Before(first.At) {
		t.Errorf("second try %+v", second)
	}
	if got.State != core.StateSent || !trace.Settled() {
		t.Errorf("state %q, settled %v", got.State, trace.Settled())
	}
}

// A send that keeps failing leaves the message failed, with its tries.
func TestFailedSendTries(t *testing.T) {
	testutil.NoRetryWait(t)
	server := testutil.Answers(t, http.StatusServiceUnavailable, "")
	trace, _ := traced(t, webhookTo(server.URL), nil)
	got := trace.Snapshot()
	if got.State != core.StateFailed || got.Rows[0].Result != core.ResultFailed || got.StepID != "s1" {
		t.Errorf("state %q, step %q, rows %+v", got.State, got.StepID, got.Rows)
	}
	// A 503 may have been taken, so it is not sent again: nothing is left to decide.
	if !trace.Settled() {
		t.Error("not settled")
	}
}

// The kill switch and an unredacted public receiver each have a word.
func TestKilledAndRefusedRows(t *testing.T) {
	server := testutil.NewFakeServer(t)
	stop := filepath.Join(t.TempDir(), "stop")
	if err := os.WriteFile(stop, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		public core.PublicPosting
		want   string
	}{
		"killed":  {core.PublicPosting{Public: true, AllowUnredactedPublic: true}, core.ResultKilled},
		"refused": {core.PublicPosting{Public: true}, core.ResultRefused},
	} {
		steps := []config.ProcessingStep{{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: server.URL, PayloadGoTemplate: "x", PublicPosting: tc.public}}}}
		trace, _ := traced(t, steps, func(*core.Store) { core.Settings.PublicKillSwitchFile = stop })
		got := trace.Snapshot()
		if got.Rows[0].Result != tc.want || len(got.Rows[0].Tries) != 0 || got.State != core.StateFinished {
			t.Errorf("%s: state %q, rows %+v", name, got.State, got.Rows)
		}
	}
	if n := len(server.All()); n != 0 {
		t.Errorf("%d requests were made", n)
	}
}

// A send held back by a delay shows as waiting, then finishes the same record.
func TestDelayedSendCompletesTrace(t *testing.T) {
	testutil.Bubble(t, delayedSendCompletesTrace)
}

func delayedSendCompletesTrace(t *testing.T) {
	server := testutil.NewBubbleServer(t)
	testutil.UseConfig(t, config.Config{})
	state := core.NewStore()
	t.Cleanup(state.Close)
	steps := []config.ProcessingStep{{Send: testutil.DelayedWebhook(server.URL, "10m")}}
	testutil.UseConfig(t, config.Config{Steps: steps})
	m := testutil.DecodeACARS(t, traceLine)
	item := core.NewItem(&m)
	p := app.NewPipeline(config.Active.Steps, state)
	p.Records = app.NewRecordStore(time.Now())
	sub, stop := p.Records.Subscribe()
	updates := sub.C()
	defer stop()
	p.Process(item)

	var seen []app.Record
	for len(seen) < 2 {
		select {
		case rec := <-updates:
			seen = append(seen, rec)
		case <-time.After(time.Hour):
			t.Fatalf("saw only %d updates: %+v", len(seen), seen)
		}
	}
	first, second := seen[0], seen[1]
	if first.ID == "" || first.ID != second.ID {
		t.Errorf("ids %q and %q", first.ID, second.ID)
	}
	if first.Outcome.State != core.StateWaiting || first.Trace[0].Result != core.ResultWaiting {
		t.Errorf("first %+v", first.Outcome)
	}
	if second.Outcome.State != core.StateSent || second.Trace[0].Result != core.ResultSent || len(second.Trace[0].Tries) != 1 {
		t.Errorf("second %+v, trace %+v", second.Outcome, second.Trace)
	}
	select {
	case rec := <-updates:
		t.Errorf("a third update: %+v", rec.Outcome)
	case <-time.After(time.Hour):
	}
}

// A send that may work at the next start leaves the message held, and the
// record says so once Work has decided.
func TestUnsentMessageIsHeld(t *testing.T) {
	id := deliveryDB(t, true, testutil.DownURL(t))
	item, err := app.LoadSaved(core.RowRef{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	state := core.NewStore()
	defer state.Close()
	p := app.NewPipeline(config.Active.Steps, state)
	p.Records = app.NewRecordStore(time.Now())
	queue := make(chan core.APMessageQeueueItem, 1)
	queue <- item
	close(queue)
	app.Work(t.Context(), queue, p.Process)
	rec, ok := p.Records.Get("m1")
	if !ok || rec.Outcome.State != core.StateHeld || rec.Trace[0].Result != core.ResultHeld || len(rec.Trace[0].Tries) == 0 {
		t.Errorf("record %+v, found %v", rec.Outcome, ok)
	}
	if kept, attention := p.Records.Kept(); kept != 1 || attention != 1 {
		t.Errorf("kept %d, needing attention %d", kept, attention)
	}
	if !item.Trace.Settled() {
		t.Error("not settled")
	}
}
