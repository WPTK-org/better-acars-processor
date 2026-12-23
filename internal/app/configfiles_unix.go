//go:build unix

package app

import (
	"os"
	"syscall"
)

// deviceOf is the number of the file system that holds path (st_dev). A test
// replaces it.
var deviceOf = func(path string) (uint64, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Dev), true //nolint:unconvert // the type of Dev differs between systems
}
