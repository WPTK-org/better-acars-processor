//go:build !windows

package signin

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

// readPrivate reads the token file. A symbolic link is not followed, and a file
// that others can read or write is made its owner's alone first.
func readPrivate(path string) ([]byte, error) {
	// Not blocking: a pipe would.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // the token file
	if errors.Is(err, syscall.ELOOP) {
		return nil, errors.New("it is a symbolic link")
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("it is not a regular file")
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := f.Chmod(0o600); err != nil {
			return nil, fmt.Errorf("others can read it, and that cannot be changed: %w", cause(err))
		}
	}
	return io.ReadAll(f)
}

// syncDir puts a rename in the folder on disk, so that a power cut does not
// bring back a spent token. A file system that cannot is left as it is. A test
// replaces it.
var syncDir = func(dir string) {
	f, err := os.Open(dir) //nolint:gosec // the token file's folder
	if err != nil {
		return
	}
	_ = f.Sync()
	_ = f.Close()
}
