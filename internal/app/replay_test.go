package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Saved traffic is old: the age and duplicate filters go by the time each
// message was recorded, not the clock. Nothing is sent or looked up, and the
// configured database is not touched.
func TestReplay(t *testing.T) {
	server := newFakeServer(t)
	database := filepath.Join(t.TempDir(), "messages.db")
	useConfig(t, Config{
		ACARSProcessorSettings: ACARSProcessorSettings{Database: ACARSProcessorDatabaseConfig{Enabled: true, SQLiteDatabasePath: database}},
		Steps: []ProcessingStep{
			{Filter: FilterStep{Builtin: BuiltinFilter{MaxAgeSeconds: 300, DuplicateWindowSeconds: 60, duplicates: newDuplicateMemory()}}},
			{Annotate: AnnotateStep{Tar1090: Tar1090Annotator{URL: server.URL}}},
			{Send: ReceiverStep{Webhook: WebHookReceiver{URL: server.URL, PayloadGoTemplate: "x"}}},
		},
	})
	oldDB, oldPath := db, sqlitePath
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
		db, sqlitePath = oldDB, oldPath
	})
	resetStats(t)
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
	if code := replay(input, &out); code != 0 {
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
	if got := server.all(); len(got) != 0 {
		t.Errorf("made %d requests", len(got))
	}
	if _, err := os.Stat(database); !os.IsNotExist(err) {
		t.Errorf("the configured database was touched: %v", err)
	}
}

// A dry run filters and annotates as usual but sends nothing.
func TestDryRunSendsNothing(t *testing.T) {
	server := newFakeServer(t)
	useConfig(t, Config{Steps: []ProcessingStep{
		{Send: ReceiverStep{Webhook: WebHookReceiver{URL: server.URL, PayloadGoTemplate: "x"}}},
	}})
	resetStats(t)
	p := newPipeline(config.Steps, newStore())
	p.noSend = true
	m := ACARSMessage{MessageText: "MADE UP"}
	p.process(APMessageQeueueItem{Message: &m, APMessage: m.Prepare()})
	if got := server.all(); len(got) != 0 || wouldSend.snapshot()["WebHookReceiver"] != 1 {
		t.Errorf("made %d requests, would send %v", len(got), wouldSend.snapshot())
	}
}
