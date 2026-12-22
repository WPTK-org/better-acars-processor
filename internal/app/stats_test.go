package app_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestStatsCountWhatHappensToMessages(t *testing.T) {
	server := testutil.NewFakeServer(t)
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{
		{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{TailCode: "N00001"}}},
		{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: server.URL, PayloadGoTemplate: "x"}}},
	}})
	testutil.NewTestDB(t)
	testutil.ResetStats(t)
	q := app.NewMessageQueue(10)
	defer q.State.Close()
	p := app.NewPipeline(config.Active.Steps, q.State)
	for _, line := range []string{
		`{"timestamp":1760000000,"label":"H1","tail":"N00001","text":"MADE UP ONE"}`,
		`{"timestamp":1760000001,"label":"H1","tail":"N00002","text":"MADE UP TWO"}`,
		`{"timestamp":1760000002,"label":"Q0","tail":"N00001"}`,
		`not json`,
	} {
		app.Ingest("acars", "", []byte(line), q, func(item core.APMessageQeueueItem) { p.Process(item) })
	}
	if got := app.Received.Snapshot()["acars"]; got != 3 {
		t.Errorf("received %d, want 3", got)
	}
	if got := app.FilteredBy.Snapshot()[app.StepModule{Step: 1, Module: "BuiltinFilter"}]; got != 1 {
		t.Errorf("filtered %d, want 1", got)
	}
	if got := app.DroppedMessages.Snapshot()["label Q0"]; got != 1 {
		t.Errorf("dropped %v", app.DroppedMessages.Snapshot())
	}
	if app.Finished.Load() != 1 || app.BadLines.Load() != 1 || core.SentTo.Snapshot()["WebHookReceiver"] != 1 {
		t.Errorf("finished %d, skipped %d, sent %v", app.Finished.Load(), app.BadLines.Load(), core.SentTo.Snapshot())
	}
	if want := "3 received, 1 lines skipped, 1 dropped at intake"; !strings.Contains(app.StatsLine(0), want) {
		t.Errorf("summary %q lacks %q", app.StatsLine(0), want)
	}
}
