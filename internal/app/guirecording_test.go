package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// copyDir copies the files of one folder into another, which is made.
func copyDir(t *testing.T, from, to string) {
	t.Helper()
	if err := os.MkdirAll(to, 0o700); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(from)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(from, e.Name())) //nolint:gosec // a fixture of this repository
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(to, e.Name()), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// The made-up recording of testdata/gui, which the browser check of the Replay page uses, gives what that check
// expects: with the draft that loosens the text length and tightens the distance, one message is newly sent, one is no
// longer sent and seven are the same; one of them was not checked for distance and one came from a ground station.
func TestGUIRecordingReplays(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "..", "testdata", "gui", "replay.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	r := newReplayEnv(t, string(text), nil)
	copyDir(t, filepath.Join("..", "..", "testdata", "gui", "recording"), filepath.Join(r.e.dir, "recording"))

	// The recorded annotations belong to the options of the Tar1090 step of the config.
	loaded, _, err := config.Parse(text, t.TempDir(), config.Options{Sandbox: true})
	if err != nil {
		t.Fatal(err)
	}
	hash := app.OptionsHash(&loaded.Config.Steps[1].Annotate.Tar1090)
	ann, err := os.ReadFile(filepath.Join("..", "..", "testdata", "gui", "recording", "ann-000000000001.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ann), `"hash":"`+hash+`"`) {
		t.Fatalf("the annotations in testdata/gui/recording are not for the Tar1090 options of testdata/gui/replay.yaml: their hash is %s", hash)
	}

	r.draftOps(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":8},
		{"op":"set","path":["Steps",2,"Filter","Builtin","BelowDistanceNm"],"value":20}]`)
	_, result := r.replay(`{"range":"all"}`)
	if number(result["newly"]) != 1 || number(result["nolonger"]) != 1 || number(result["same"]) != 7 {
		t.Errorf("newly, no longer, same: %v %v %v", result["newly"], result["nolonger"], result["same"])
	}
	running, draft := totalsOf(t, result, "running"), totalsOf(t, result, "draft")
	if got := running["notChecked"].(map[string]any); number(got["s3"]) != 1 || len(got) != 1 {
		t.Errorf("not checked (running): %v", got)
	}
	if number(running["wouldSendTotal"]) != 6 || number(draft["wouldSendTotal"]) != 6 {
		t.Errorf("would send: running %v, draft %v", running["wouldSendTotal"], draft["wouldSendTotal"])
	}
	_, rows := r.rows("")
	var ground int
	for _, row := range rows {
		if row["from"] == "Ground station" {
			ground++
		}
	}
	if ground != 1 {
		t.Errorf("%d rows from a ground station, want 1", ground)
	}
}
