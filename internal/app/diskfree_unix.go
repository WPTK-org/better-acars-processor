//go:build !windows

package app

import "golang.org/x/sys/unix"

// freeBytes is how much a program that is not root may still write in the file
// system that holds dir.
func freeBytes(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	// The field types differ by system.
	return uint64(st.Bavail) * uint64(st.Bsize), nil //nolint:unconvert,gosec // both are non-negative
}
