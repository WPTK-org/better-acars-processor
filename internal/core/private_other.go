//go:build !windows

package core

import "os"

// restrictToOwner makes path readable and writable by its owner only. A folder
// also gets the right to be entered.
func restrictToOwner(path string, dir bool) error {
	if dir {
		return os.Chmod(path, 0o700)
	}
	return os.Chmod(path, 0o600)
}
