package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Each send appends one line, also from several workers and after a restart.
func TestJSONLinesReceiver(t *testing.T) {
	useConfig(t, Config{})
	path := filepath.Join(t.TempDir(), "messages.jsonl")
	r := JSONLinesReceiver{Path: path}
	for range 2 { // two runs of the program
		state := newStore()
		var workers sync.WaitGroup
		for range 10 {
			workers.Go(func() {
				if err := send(r, state, receivedMessage()); err != nil {
					t.Error(err)
				}
			})
		}
		workers.Wait()
		state.close()
	}
	lines := strings.Split(strings.TrimSuffix(readFile(t, path), "\n"), "\n")
	if len(lines) != 20 {
		t.Fatalf("%d lines, want 20", len(lines))
	}
	for _, line := range lines {
		var m APMessage
		if err := json.Unmarshal([]byte(line), &m); err != nil || m[ACARSProcessorPrefix+"TailCode"] != "N00001" {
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
	useConfig(t, Config{})
	old := configFilePath
	t.Cleanup(func() { configFilePath = old })
	configFilePath = filepath.Join(t.TempDir(), "config.yaml")
	state := newStore()
	t.Cleanup(state.close)
	if err := send(JSONLinesReceiver{Path: "made-up.jsonl"}, state, receivedMessage()); err != nil {
		t.Fatal(err)
	}
	readFile(t, filepath.Join(filepath.Dir(configFilePath), "made-up.jsonl"))
}
