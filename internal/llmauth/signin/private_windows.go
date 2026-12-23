package signin

import (
	"errors"
	"io/fs"
	"os"
)

// readPrivate reads the token file. A symbolic link is not followed. Who may
// read it is in the access list it was written with.
func readPrivate(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, errors.New("it is a symbolic link")
	}
	return os.ReadFile(path) //nolint:gosec // the token file
}

// syncDir does nothing: Windows has no sync of a folder. A test replaces it.
var syncDir = func(string) {}
