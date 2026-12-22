package receivers_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Each send appends one line, also from several workers and after a restart.
func TestJSONLinesReceiver(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	path := filepath.Join(t.TempDir(), "messages.jsonl")
	r := receivers.JSONLinesReceiver{Path: path}
	for range 2 { // two runs of the program
		state := core.NewStore()
		var workers sync.WaitGroup
		for range 10 {
			workers.Go(func() {
				if err := testutil.Send(r, state, testutil.ReceivedMessage()); err != nil {
					t.Error(err)
				}
			})
		}
		workers.Wait()
		state.Close()
	}
	lines := strings.Split(strings.TrimSuffix(testutil.ReadFile(t, path), "\n"), "\n")
	if len(lines) != 20 {
		t.Fatalf("%d lines, want 20", len(lines))
	}
	for _, line := range lines {
		var m core.APMessage
		if err := json.Unmarshal([]byte(line), &m); err != nil || m[core.ACARSProcessorPrefix+"TailCode"] != "N00001" {
			t.Fatalf("%v: %s", err, line)
		}
	}
	// Closing the store released the file.
	if err := os.Remove(path); err != nil {
		t.Error(err)
	}
}

// A relative path goes beside the config file.
func TestJSONLinesPathBesideConfig(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(t.TempDir(), "config.yaml")
	state := core.NewStore()
	t.Cleanup(state.Close)
	if err := testutil.Send(receivers.JSONLinesReceiver{Path: "made-up.jsonl"}, state, testutil.ReceivedMessage()); err != nil {
		t.Fatal(err)
	}
	testutil.ReadFile(t, filepath.Join(filepath.Dir(core.ConfigFilePath), "made-up.jsonl"))
}

// A line cut off by a failed write does not take the next one with it, and the
// file is opened again after a write error.
func TestJSONLinesAfterFailedWrite(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	path := filepath.Join(t.TempDir(), "messages.jsonl")
	if err := os.WriteFile(path, []byte(`{"cut":`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := receivers.JSONLinesReceiver{Path: path}
	state := core.NewStore()
	t.Cleanup(state.Close)
	if err := testutil.Send(r, state, testutil.ReceivedMessage()); err != nil {
		t.Fatal(err)
	}
	// The handle stops working.
	file := core.Keep(state, receivers.JSONLinesKey(path), func() *receivers.JSONLinesFile { return nil })
	_ = file.File.Close()
	if err := testutil.Send(r, state, testutil.ReceivedMessage()); err == nil {
		t.Error("no error from a closed file")
	}
	if err := testutil.Send(r, state, testutil.ReceivedMessage()); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(testutil.ReadFile(t, path), "\n"), "\n")
	if len(lines) != 3 || lines[0] != `{"cut":` || !strings.HasPrefix(lines[1], "{") || !strings.HasPrefix(lines[2], "{") {
		t.Errorf("%q", lines)
	}
}
