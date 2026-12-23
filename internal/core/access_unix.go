//go:build unix

package core

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// keepAccess gives f the permission bits of like and, as far as this process
// may, its owner and group. A process that is not root cannot give a file to
// another user, and then the file stays its own.
func keepAccess(f *os.File, like fs.FileInfo) error {
	if st, ok := like.Sys().(*syscall.Stat_t); ok {
		if err := f.Chown(int(st.Uid), int(st.Gid)); err != nil && !errors.Is(err, syscall.EPERM) {
			return err
		}
	}
	// After the owner, because a change of owner clears the set-id bits.
	return f.Chmod(like.Mode() & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky))
}
