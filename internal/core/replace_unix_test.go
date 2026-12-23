//go:build unix

package core_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// A replaced file keeps the permission bits it had; a written one is private.
func TestReplaceFileKeepsMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("old\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := core.ReplaceFile(path, []byte("new\n")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, want 0640", info.Mode().Perm())
	}
	if data, _ := os.ReadFile(path); string(data) != "new\n" {
		t.Errorf("content %q", data)
	}
	if err := core.WriteAtomic(path, []byte("again\n")); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("WriteAtomic mode %v, want 0600", info.Mode().Perm())
	}
}

// A file that is not there is made as WriteAtomic makes it.
func TestReplaceFileNew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := core.ReplaceFile(path, []byte("x\n")); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", info, err)
	}
}
