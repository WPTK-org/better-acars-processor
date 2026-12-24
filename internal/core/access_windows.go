//go:build windows

package core

import (
	"errors"
	"io/fs"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// heldFor is how long rename waits for a program that has the file open.
const heldFor = 500 * time.Millisecond

// renamePause is the wait between two tries; a test replaces it.
var renamePause = func() { time.Sleep(20 * time.Millisecond) }

// rename is os.Rename, which Windows refuses while another program has either
// file open, as a backup or an antivirus program does for a moment. So it is
// tried again for a short time.
func rename(from, to string) error {
	deadline := time.Now().Add(heldFor)
	for {
		err := os.Rename(from, to)
		held := errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
		if !held || time.Now().After(deadline) {
			return err
		}
		renamePause()
	}
}

// keepAccess gives f the access list of the file at path, which f is to replace:
// the same entries, and inheriting the folder's list if that file does.
func keepAccess(f *os.File, path string, _ fs.FileInfo) error {
	old, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	control, _, err := old.Control()
	if err != nil {
		return err
	}
	list, _, err := old.DACL()
	if err != nil {
		return err
	}
	inherits := windows.SECURITY_INFORMATION(windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	if control&windows.SE_DACL_PROTECTED != 0 {
		inherits = windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	return windows.SetNamedSecurityInfo(f.Name(), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|inherits, nil, nil, list, nil)
}
