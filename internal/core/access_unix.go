//go:build unix

package core

import (
	"io/fs"
	"os"
	"sync"
	"syscall"

	log "github.com/sirupsen/logrus"
)

// rename is os.Rename: an open file is no matter here, as it is on Windows.
func rename(from, to string) error { return os.Rename(from, to) }

// chown gives a file to a user and group; a test replaces it to make the change
// fail as a network share or a container volume makes it.
var chown = func(f *os.File, uid, gid int) error { return f.Chown(uid, gid) }

var chownFailureLogged sync.Once

// keepAccess gives f the permission bits of like and, as far as this process
// may, its owner and group. The mode must be kept, so a failure to set it is
// returned. The owner is best effort: a process that is not root cannot give a
// file to another user, and a share, a container volume or a FUSE mount answers
// EINVAL or ENOTSUP for a chown that would have changed nothing. The file then
// stays its own, and the failure is logged once at debug level.
func keepAccess(f *os.File, _ string, like fs.FileInfo) error {
	if st, ok := like.Sys().(*syscall.Stat_t); ok && ownerDiffers(f, st) {
		if err := chown(f, int(st.Uid), int(st.Gid)); err != nil {
			chownFailureLogged.Do(func() {
				log.Debugf("the owner of a replaced file could not be kept (%v); the mode is", err)
			})
		}
	}
	// After the owner, because a change of owner clears the set-id bits.
	return f.Chmod(like.Mode() & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky))
}

// ownerDiffers tells whether f is owned by someone other than st says. Where
// that cannot be told, it says yes and the chown is tried.
func ownerDiffers(f *os.File, st *syscall.Stat_t) bool {
	info, err := f.Stat()
	if err != nil {
		return true
	}
	own, ok := info.Sys().(*syscall.Stat_t)
	return !ok || own.Uid != st.Uid || own.Gid != st.Gid
}
