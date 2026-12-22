package core

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
)

// UpdateFile writes contents to filePath if that changes the file, and reports
// whether it did.
func UpdateFile(filePath string, contents []byte) (changed bool, err error) {
	current, err := os.ReadFile(filePath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err == nil && bytes.Equal(current, contents) {
		return false, nil
	}
	return true, os.WriteFile(filePath, contents, 0o644) //nolint:gosec // generated files of a source checkout
}
