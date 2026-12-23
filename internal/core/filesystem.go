package core

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// UpdateFile writes contents to filePath if that changes the file, and reports
// whether it did.
func UpdateFile(filePath string, contents []byte) (changed bool, err error) {
	current, err := os.ReadFile(filePath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err == nil && bytes.Equal(current, contents) {
		return false, nil
	}
	return true, os.WriteFile(filePath, contents, 0o644) //nolint:gosec // generated files of a source checkout
}

// WriteAtomic replaces the file at path with data, so a reader sees the old
// file or the new one and never half of it. The file is private to its owner
// (see restrictToOwner) and is on disk before it takes the place of the old
// one. A path that is a symbolic link is refused rather than followed, so a
// link cannot send the write somewhere else. The folder must exist.
//
// shortcut: the folder itself is not synced after the rename, so a power cut
// right after can bring the old file back; sync it if that ever matters.
func WriteAtomic(path string, data []byte) error {
	return writeAtomic(path, data, nil)
}

// ReplaceFile is WriteAtomic for a file that is somebody's: when the file is
// there, the new one gets its permission bits and, where this process may give
// it away, its owner and group, so replacing a config does not change who can
// read it.
//
// shortcut: Windows has no mode bits to copy, and the new file there is private
// to its owner as WriteAtomic makes it; carry the access list over if a config
// is ever shared with a service account.
func ReplaceFile(path string, data []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		info = nil
	}
	return writeAtomic(path, data, info)
}

// writeAtomic is WriteAtomic; like, when set, is the file the new one is to
// resemble.
func writeAtomic(path string, data []byte, like fs.FileInfo) (err error) {
	if err := refuseSymlink(path); err != nil {
		return err
	}
	// CreateTemp opens with O_EXCL and mode 0600, so nobody else's file is
	// reused and no one else can read it.
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if err = restrictToOwner(tmp.Name(), false); err != nil {
		return err
	}
	if like != nil {
		if err = keepAccess(tmp, like); err != nil {
			return err
		}
	}
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	// Looked at again, so a link made while the temp file was written is caught.
	if err = refuseSymlink(path); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ErrSymbolicLink is what a write that was refused for a link wraps.
var ErrSymbolicLink = errors.New("a symbolic link")

func refuseSymlink(path string) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case info.Mode()&fs.ModeSymlink != 0:
		return fmt.Errorf("%s is a symbolic link, which is not written through: %w", path, ErrSymbolicLink)
	}
	return nil
}

// MkdirPrivate creates the folder, and the ones above it, and makes the last
// one private to its owner. What is made in it is private too.
func MkdirPrivate(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return restrictToOwner(path, true)
}
