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
	p, err := Prepare(path, data)
	if err != nil {
		return err
	}
	return p.Commit()
}

// ReplaceFile is WriteAtomic for a file that is somebody's: when the file is
// there, the new one gets its permission bits and, where this process may give
// it away, its owner and group, or on Windows its access list. So replacing a
// config, or resetting the password, does not change who can read the file: the
// program may run as another account than the one that replaces it.
func ReplaceFile(path string, data []byte) error {
	p, err := PrepareReplace(path, data)
	if err != nil {
		return err
	}
	return p.Commit()
}

// Prepared is a file that is written and on disk beside the one whose place it
// is to take. One of Commit and Discard ends it. Two files that belong together
// are both prepared before either is committed, so that a full disk changes none.
type Prepared struct{ tmp, path string }

// Prepare is WriteAtomic up to the moment the file takes its place.
func Prepare(path string, data []byte) (*Prepared, error) { return prepare(path, data, nil) }

// PrepareReplace is ReplaceFile up to the moment the file takes its place.
func PrepareReplace(path string, data []byte) (*Prepared, error) {
	info, err := os.Stat(path)
	if err != nil {
		info = nil
	}
	return prepare(path, data, info)
}

// Commit puts the file in its place.
func (p *Prepared) Commit() error {
	// Looked at again, so a link made since the file was prepared is caught.
	err := refuseSymlink(p.path)
	if err == nil {
		err = os.Rename(p.tmp, p.path)
	}
	if err != nil {
		p.Discard()
	}
	return err
}

// Discard removes the file, and leaves the one in its place as it is.
func (p *Prepared) Discard() { _ = os.Remove(p.tmp) }

// prepare is Prepare; like, when set, is the file the new one is to resemble.
func prepare(path string, data []byte, like fs.FileInfo) (_ *Prepared, err error) {
	if err := refuseSymlink(path); err != nil {
		return nil, err
	}
	// CreateTemp opens with O_EXCL and mode 0600, so nobody else's file is
	// reused and no one else can read it.
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if err = restrictToOwner(tmp.Name(), false); err != nil {
		return nil, err
	}
	if like != nil {
		if err = keepAccess(tmp, path, like); err != nil {
			return nil, err
		}
	}
	if _, err = tmp.Write(data); err != nil {
		return nil, err
	}
	if err = tmp.Sync(); err != nil {
		return nil, err
	}
	if err = tmp.Close(); err != nil {
		return nil, err
	}
	return &Prepared{tmp.Name(), path}, nil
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
