//go:build windows

package config

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func init() { evalSymlinks = followLinks }

// followLinks is filepath.EvalSymlinks that also follows a junction, which that
// function does not: a junction in the config folder that leads out of it makes
// a file outside it, and a symbolic link needs a privilege that a junction does not.
func followLinks(p string) (string, error) {
	p, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	size := uint32(windows.MAX_PATH)
	buf := make([]uint16, size)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], size, 0)
		if err != nil {
			return "", err
		}
		if n < size {
			final := windows.UTF16ToString(buf[:n])
			if rest, ok := strings.CutPrefix(final, `\\?\UNC\`); ok {
				return `\\` + rest, nil
			}
			return strings.TrimPrefix(final, `\\?\`), nil
		}
		size = n + 1
		buf = make([]uint16, size)
	}
}
