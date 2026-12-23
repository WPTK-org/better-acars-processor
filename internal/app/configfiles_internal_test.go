package app

import (
	"os"
	"path/filepath"
	"testing"
)

// A config that is not there is not a change; one that differs is.
func TestChangedOnDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if changedOnDisk(path, []byte("Steps: []\n")) {
		t.Error("no file is a change")
	}
	if err := os.WriteFile(path, []byte("Steps: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if changedOnDisk(path, []byte("Steps: []\n")) {
		t.Error("the same file is a change")
	}
	if !changedOnDisk(path, []byte("Steps: [] # other\n")) {
		t.Error("a different file is not a change")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if !changedOnDisk(path, []byte("Steps: []\n")) {
		t.Error("a file that cannot be read is not a change")
	}
}
