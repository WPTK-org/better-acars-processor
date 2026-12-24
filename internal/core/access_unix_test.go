//go:build unix

package core

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// foreign is a file whose owner is somebody else's, as the file of a share is.
type foreign struct{ fs.FileInfo }

func (f foreign) Sys() any {
	st := *f.FileInfo.Sys().(*syscall.Stat_t)
	st.Uid++
	return &st
}

// A file system that refuses the change of owner does not fail the replace, and
// the mode is kept. A file that already has the owner is not chowned at all.
func TestKeepAccessOwnerIsBestEffort(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.EINVAL, syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.EPERM} {
		t.Run(errno.Error(), func(t *testing.T) {
			dir := t.TempDir()
			old := filepath.Join(dir, "old")
			if err := os.WriteFile(old, nil, 0o640); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(old, 0o640); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(old)
			if err != nil {
				t.Fatal(err)
			}
			tmp, err := os.Create(filepath.Join(dir, "tmp"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tmp.Close() })
			calls := 0
			saved := chown
			chown = func(*os.File, int, int) error { calls++; return &fs.PathError{Op: "chown", Err: errno} }
			t.Cleanup(func() { chown = saved })

			if err := keepAccess(tmp, old, info); err != nil {
				t.Fatalf("same owner: %v", err)
			}
			if calls != 0 {
				t.Errorf("chown was called %d times for a file that has the owner", calls)
			}
			if err := keepAccess(tmp, old, foreign{info}); err != nil {
				t.Fatalf("keepAccess = %v for %v", err, errors.Unwrap(err))
			}
			if calls != 1 {
				t.Errorf("chown was called %d times for another owner", calls)
			}
			if got, _ := tmp.Stat(); got.Mode().Perm() != 0o640 {
				t.Errorf("mode %v, want 0640", got.Mode().Perm())
			}
		})
	}
}
