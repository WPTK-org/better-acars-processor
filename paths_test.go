package main

import (
	"os"
	"path/filepath"
	"testing"
)

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Without -c, a config.yaml in the working folder wins, then one beside the
// program.
func TestFindConfig(t *testing.T) {
	work, program := t.TempDir(), t.TempDir()
	t.Chdir(work)
	if got := findConfig(program); got != "config.yaml" {
		t.Errorf("nothing anywhere: %q", got)
	}
	touch(t, filepath.Join(program, "config.yaml"))
	if got := findConfig(program); got != filepath.Join(program, "config.yaml") {
		t.Errorf("beside the program: %q", got)
	}
	touch(t, "config.yaml")
	if got := findConfig(program); got != "config.yaml" {
		t.Errorf("in the working folder: %q", got)
	}
}

// A relative database path is kept if the file is there, and otherwise starts
// at the config file's folder.
func TestBesideConfig(t *testing.T) {
	work, configDir := t.TempDir(), t.TempDir()
	t.Chdir(work)
	old := configFilePath
	t.Cleanup(func() { configFilePath = old })
	configFilePath = filepath.Join(configDir, "config.yaml")

	if got, want := besideConfig("./messages.db"), filepath.Join(configDir, "messages.db"); got != want {
		t.Errorf("new database: %q, want %q", got, want)
	}
	for _, unchanged := range []string{":memory:", "file:x.db", filepath.Join(work, "a.db")} {
		if got := besideConfig(unchanged); got != unchanged {
			t.Errorf("%q became %q", unchanged, got)
		}
	}
	touch(t, "messages.db")
	if got := besideConfig("./messages.db"); got != "./messages.db" {
		t.Errorf("existing database: %q", got)
	}
}
