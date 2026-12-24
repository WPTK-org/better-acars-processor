package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Saved traffic is old: the age and duplicate filters go by the time each
// message was recorded, not the clock. Nothing is sent or looked up, and the
// configured database is not touched.
func TestReplay(t *testing.T) {
	server := testutil.NewFakeServer(t)
	database := filepath.Join(t.TempDir(), "messages.db")
	testutil.UseConfig(t, config.Config{
		ACARSProcessorSettings: core.ACARSProcessorSettings{Database: core.ACARSProcessorDatabaseConfig{Enabled: true, SQLiteDatabasePath: database}},
		Steps: []config.ProcessingStep{
			{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{MaxAgeSeconds: 300, DuplicateWindowSeconds: 60}}},
			{Annotate: annotators.AnnotateStep{Tar1090: annotators.Tar1090Annotator{URL: server.URL}}},
			{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: server.URL, PayloadGoTemplate: "x"}}},
		},
	})
	config.Active.Steps[0].Filter.InitMemory()
	oldDB, oldPath := core.DB, core.SqlitePath
	t.Cleanup(func() {
		sqlDB, err := core.DB.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
		core.DB, core.SqlitePath = oldDB, oldPath
	})
	testutil.ResetStats(t)
	input := filepath.Join(t.TempDir(), "saved.jsonl")
	lines := []string{
		`{"timestamp":1600000000,"label":"H1","tail":"N00001","text":"SECRET ONE"}`,
		// A repeat within the window, then one well after it.
		`{"timestamp":1600000030,"label":"H1","tail":"N00001","text":"SECRET ONE"}`,
		`{"timestamp":1600000600,"label":"H1","tail":"N00001","text":"SECRET ONE"}`,
		`{"vdl2":{"t":{"sec":1600000601},"avlc":{"acars":{"reg":"N00002","label":"H1","msg_text":"SECRET TWO"}}}}`,
		`{"timestamp":1600000602,"label":"Q0","tail":"N00001"}`,
		``,
		`not json`,
	}
	if err := os.WriteFile(input, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if code := app.Replay(input, &out); code != 0 {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
	for _, want := range []string{
		"lines read: 6", "skipped: 1", "dropped at intake: 1", "label Q0: 1",
		"filtered: 1", "step 1 BuiltinFilter: 1", "finished all steps: 3",
		"WebHookReceiver: 3", "Annotators were skipped (step 2 Tar1090Annotator)",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "SECRET") {
		t.Errorf("totals hold message text:\n%s", out.String())
	}
	if got := server.All(); len(got) != 0 {
		t.Errorf("made %d requests", len(got))
	}
	if _, err := os.Stat(database); !os.IsNotExist(err) {
		t.Errorf("the configured database was touched: %v", err)
	}
}

// A dry run filters and annotates as usual but sends nothing.
func TestDryRunSendsNothing(t *testing.T) {
	server := testutil.NewFakeServer(t)
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{
		{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: server.URL, PayloadGoTemplate: "x"}}},
	}})
	testutil.ResetStats(t)
	p := app.NewPipeline(config.Active.Steps, core.NewStore())
	p.NoSend = true
	m := core.ACARSMessage{MessageText: "MADE UP"}
	p.Process(core.APMessageQeueueItem{Message: &m, APMessage: m.Prepare()})
	if got := server.All(); len(got) != 0 || app.WouldSend.Snapshot()["WebHookReceiver"] != 1 {
		t.Errorf("made %d requests, would send %v", len(got), app.WouldSend.Snapshot())
	}
}

// A feed that says nothing of a block's status holds it for its longest copy, by
// the time that passed between the lines: a copy an hour later is another message.
// At the end of the file no line follows, and what is held goes on.
func TestReplayFlushesHold(t *testing.T) {
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{
		ACARSHub: core.ACARSHubConfig{Intake: core.IntakeConfig{WaitForLongestSeconds: 30}},
	}})
	testutil.ResetStats(t)
	oldDB, oldPath := core.DB, core.SqlitePath
	t.Cleanup(func() {
		if sqlDB, err := core.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		core.DB, core.SqlitePath = oldDB, oldPath
	})
	input := filepath.Join(t.TempDir(), "saved.jsonl")
	lines := []string{
		`{"timestamp":1600000000,"tail":"N00001","label":"81","msgno":"M01A","text":"MADE UP"}`,
		`{"timestamp":1600000001,"tail":"N00001","label":"81","msgno":"M01A","text":"MADE UP MESSAGE"}`,
		`{"timestamp":1600000002,"tail":"N00002","label":"81","msgno":"M02A","text":"ANOTHER"}`,
		`{"timestamp":1600003600,"tail":"N00001","label":"81","msgno":"M01A","text":"MADE UP LATER"}`,
	}
	if err := os.WriteFile(input, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if code := app.Replay(input, &out); code != 0 {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
	for _, want := range []string{"lines read: 4", "finished all steps: 3", "shorter copy of a block: 1"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

// The names of the replay's answers are fixed by the contract: the Replay page
// is built on them.
func TestReplayShape(t *testing.T) {
	wantNames(t, "ReplayJob", jsonNames(reflect.TypeFor[app.ReplayJob](), ""), []string{
		"id", "state", "done", "done.running", "done.draft", "total", "startedAt", "error",
	})
	totals := []string{
		"read", "skipped", "intake", "intake[].reason", "intake[].count", "intakeTotal", "filtered", "notChecked",
		"annotatorSkipped", "filteredTotal", "finished", "wouldSend", "wouldSendTotal", "seconds",
	}
	want := []string{
		"source", "source.name", "source.lines", "source.from", "source.to", "source.capped", "source.unnumbered",
		"ranAt", "runningRev", "draftRev", "stale", "running", "draft", "newly", "nolonger", "same",
	}
	for _, name := range totals {
		want = append(want, "running."+name, "draft."+name)
	}
	wantNames(t, "ReplayResult", jsonNames(reflect.TypeFor[app.ReplayResult](), ""), want)
	wantNames(t, "PreviewStatus", jsonNames(reflect.TypeFor[app.PreviewStatus](), ""), []string{
		"draftRev", "ranAt", "state", "reason",
	})
}

// A record that a preview covers carries the draft's side and the change, and
// one that it does not carries neither.
func TestRecordDraftJSON(t *testing.T) {
	plain, err := json.Marshal(app.Record{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), `"draft"`) || strings.Contains(string(plain), `"change"`) {
		t.Errorf("a record with no preview: %s", plain)
	}
	covered, err := json.Marshal(app.Record{Change: app.ChangeNewly, Draft: &app.DraftSide{Outcome: core.Outcome{State: core.StateWouldSend, Unchecked: []string{"n1"}}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"change":"newly"`, `"draft":{"outcome":{"state":"wouldsend","unchecked":["n1"]},"trace":null}`} {
		if !strings.Contains(string(covered), want) {
			t.Errorf("record lacks %s: %s", want, covered)
		}
	}
}
