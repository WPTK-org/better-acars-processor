//go:build !windows

package app

import (
	"os"
	"path/filepath"
	"testing"
)

// assertPrivate checks that only the owner can use path.
func assertPrivate(t *testing.T, path string, dir bool) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	want := os.FileMode(0o600)
	if dir {
		want = 0o700
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s has mode %o, want %o", path, got, want)
	}
}

// A recording folder that was made with looser permissions is tightened when it
// is opened, and what is recorded in it is private.
func TestRecordingFolderTightened(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "recording")
	if err := os.Mkdir(dir, 0o755); err != nil { //nolint:gosec // the loose folder the test starts from
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // as above, whatever the umask
		t.Fatal(err)
	}
	r, _, err := openRecorder(dir, 1<<20, 1<<18)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close(0)
	assertPrivate(t, dir, true)
}
