//go:build windows

package core

import (
	"os"
	"path/filepath"
	"testing"
)

// A program that has the file open for a moment, as a backup or an antivirus
// program does, does not make a save fail. One that keeps it open does.
func TestReplaceWaitsForAnOpenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.draft.yaml")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	if err := WriteAtomic(path, []byte("new")); err == nil {
		t.Fatal("a file that stays open was replaced")
	}
	pauses, old := 0, renamePause
	defer func() { renamePause = old }()
	renamePause = func() {
		if pauses++; pauses == 2 {
			_ = held.Close()
		}
	}
	if err := WriteAtomic(path, []byte("new")); err != nil || pauses != 2 {
		t.Errorf("%v after %d waits", err, pauses)
	}
	if data, err := os.ReadFile(path); string(data) != "new" || err != nil {
		t.Errorf("%q %v", data, err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".*.tmp")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}
