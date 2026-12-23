//go:build !unix

package core

import (
	"io/fs"
	"os"
)

// keepAccess does nothing here: see ReplaceFile.
func keepAccess(*os.File, fs.FileInfo) error { return nil }
