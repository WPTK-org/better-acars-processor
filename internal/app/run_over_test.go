package app_test

import (
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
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

// runs starts a run's shutdown context, and next ends it and starts the one of
// the run after it, as an Apply does.
func runs(t *testing.T) (next func()) {
	t.Helper()
	first, cancel := context.WithCancel(context.Background())
	restore := core.SetShutdown(first)
	return func() {
		cancel()
		restore()
		t.Cleanup(core.SetShutdown(context.Background()))
	}
}

// A worker that outlives its run finishes nothing and takes no more messages,
// although the next run is up by then.
func TestWorkerOfARunThatIsOver(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.OpenDB(t, filepath.Join(t.TempDir(), "late.db"))
	if err := core.DB.AutoMigrate(core.ACARSMessage{}, core.VDLM2Message{}); err != nil {
		t.Fatal(err)
	}
	messages := []core.ACARSMessage{{MessageText: "MADE UP 1"}, {MessageText: "MADE UP 2"}}
	if err := core.DB.Create(&messages).Error; err != nil {
		t.Fatal(err)
	}
	queue := make(chan core.APMessageQeueueItem, 2)
	for i := range messages {
		queue <- core.APMessageQeueueItem{Message: &messages[i]}
	}
	close(queue)
	next := runs(t)
	handled := 0
	app.Work(context.Background(), queue, func(core.APMessageQeueueItem) bool {
		handled++
		next()
		return false
	})
	if handled != 1 {
		t.Errorf("%d messages were handled, want 1", handled)
	}
	var left int64
	if err := core.DB.Model(&core.ACARSMessage{}).Where("processed = ?", false).Count(&left).Error; err != nil {
		t.Fatal(err)
	}
	if left != 2 {
		t.Errorf("%d messages are left for the next start, want both", left)
	}
}

// A message that is still in a step when its run ends does not reach the next.
func TestStepsOfARunThatIsOver(t *testing.T) {
	testutil.ResetStats(t)
	first, second := testutil.NewFakeServer(t), testutil.NewFakeServer(t)
	next := runs(t)
	first.Respond = func(http.ResponseWriter, *http.Request) { next() }
	send := func(url string) config.ProcessingStep {
		return config.ProcessingStep{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: url, Method: http.MethodPost, PayloadGoTemplate: "x"}}}
	}
	steps := []config.ProcessingStep{send(first.URL), send(second.URL)}
	testutil.UseConfig(t, config.Config{Steps: steps})
	p := app.NewPipeline(steps, core.NewStore())
	item := core.APMessageQeueueItem{APMessage: core.APMessage{core.ACARSProcessorPrefix + "MessageText": "MADE UP"}, Trace: core.NewTrace()}
	if !p.Process(item) {
		t.Error("the message is not left for the next start")
	}
	if a, b := len(first.All()), len(second.All()); a != 1 || b != 0 {
		t.Errorf("the first step posted %d times and the second %d, want 1 and 0", a, b)
	}
	if n := app.Finished.Load(); n != 0 {
		t.Errorf("%d messages counted as finished", n)
	}
}

// Nor does it go on inside its step: what the filter or the annotator was at when
// the run ended is the last of it.
func TestPartsOfAStepOfARunThatIsOver(t *testing.T) {
	for _, last := range []string{"filter", "annotator"} {
		t.Run(last, func(t *testing.T) {
			testutil.LLMEnv(t, core.LLMSettings{})
			filter, annotator := testutil.FakeModel(t, testutil.Yes), testutil.FakeModel(t, `{"summary": "MADE UP"}`)
			receiver := testutil.NewFakeServer(t)
			next, slow, want := runs(t), filter, 0
			if last == "annotator" {
				slow, want = annotator, 1
			}
			answer := slow.Respond
			slow.Respond = func(w http.ResponseWriter, r *http.Request) {
				next()
				answer(w, r)
			}
			p := app.NewPipeline([]config.ProcessingStep{{
				Filter:   filters.FilterStep{LLM: testutil.LLMFilter(filter.URL)},
				Annotate: annotators.AnnotateStep{LLM: testutil.MakeLLMAnnotator(annotator.URL)},
				Send:     receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: receiver.URL, Method: http.MethodPost, PayloadGoTemplate: "x"}},
			}}, core.NewStore())
			item := core.APMessageQeueueItem{APMessage: core.APMessage{core.ACARSProcessorPrefix + "MessageText": "MADE UP"}, Trace: core.NewTrace()}
			if !p.Process(item) {
				t.Error("the message is not left for the next start")
			}
			if n := len(filter.All()); n != 1 {
				t.Errorf("the filter asked %d times, want once", n)
			}
			if n := len(annotator.All()); n != want {
				t.Errorf("the annotator asked %d times, want %d", n, want)
			}
			if n := len(receiver.All()); n != 0 {
				t.Errorf("%d posts after the run ended", n)
			}
		})
	}
}

// The end of a run in the last step cuts a message short as in any other: it is not
// finished, and its position is not kept in the database of the next run.
func TestLastStepOfARunThatIsOver(t *testing.T) {
	for _, last := range []string{"filter", "annotator", "receiver"} {
		t.Run(last, func(t *testing.T) {
			testutil.LLMEnv(t, core.LLMSettings{})
			testutil.TrackDB(t)
			testutil.ResetStats(t)
			next := runs(t)
			var step config.ProcessingStep
			var server *testutil.FakeServer
			switch last {
			case "filter":
				server = testutil.FakeModel(t, testutil.Yes)
				step.Filter.LLM = testutil.LLMFilter(server.URL)
			case "annotator":
				server = testutil.FakeModel(t, `{"summary": "MADE UP"}`)
				step.Annotate.LLM = testutil.MakeLLMAnnotator(server.URL)
			case "receiver":
				server = testutil.NewFakeServer(t)
				step.Send.Webhook = receivers.WebHookReceiver{URL: server.URL, Method: http.MethodPost, PayloadGoTemplate: "x"}
			}
			answer := server.Respond
			server.Respond = func(w http.ResponseWriter, r *http.Request) {
				next()
				if answer != nil {
					answer(w, r)
				}
			}
			p := app.NewPipeline([]config.ProcessingStep{step}, core.NewStore())
			p.Tracks = true
			m := testutil.Message("", "N00001", "H1", "", "MADE UP")
			m[core.ACARSProcessorPrefix+"AircraftLatitude"], m[core.ACARSProcessorPrefix+"AircraftLongitude"] = 40.0, -75.0
			if !p.Process(core.APMessageQeueueItem{APMessage: m, Trace: core.NewTrace()}) {
				t.Error("the message is not left for the next start")
			}
			if n := len(server.All()); n != 1 {
				t.Fatalf("%d requests, want 1: the run did not end in the step", n)
			}
			if n := app.Finished.Load(); n != 0 {
				t.Errorf("%d messages counted as finished", n)
			}
			var kept int64
			if err := core.DB.Model(&app.TrackPoint{}).Count(&kept).Error; err != nil || kept != 0 {
				t.Errorf("%d positions kept, %v", kept, err)
			}
		})
	}
}

// An Apply says so when some work of the run before did not stop in time.
func TestApplySaysWorkDidNotStop(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	a.e.host.Run().Queue.Running.Go(func() { <-release })
	a.ok(setDebug)
	wantStatus(t, a.apply(""), http.StatusAccepted)
	for deadline := time.Now().Add(core.ShutdownGrace + core.CancelGrace + 20*time.Second); a.e.host.JobBusy(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the job did not end")
		}
	}
	job := a.e.host.JobNow()
	if job.State != app.JobDone || !slices.ContainsFunc(job.Lines, func(l string) bool { return strings.Contains(l, "did not stop in time") }) {
		t.Errorf("state %s, lines %q", job.State, job.Lines)
	}
}
