//go:build !windows

package core

import (
	"errors"
	"os"
	"syscall"
)

// restrictToOwner makes path readable and writable by its owner only. A folder
// also gets the right to be entered.
func restrictToOwner(path string, dir bool) error {
	if dir {
		return os.Chmod(path, 0o700) //nolint:gosec // a folder needs the execute bit to be entered; only the owner gets any access
	}
	return os.Chmod(path, 0o600)
}

// permissionsUnsupported reports whether err from restrictToOwner means the file
// system cannot hold permissions at all (FAT, exFAT and some network shares:
// chmod answers "not supported", or "not permitted" on a file the caller just
// made), and not that restricting this file failed.
func permissionsUnsupported(err error) bool {
	return errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP) ||
		errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EPERM)
}

// errNoPermissions is an error permissionsUnsupported accepts; a test uses it.
var errNoPermissions error = syscall.ENOTSUP
