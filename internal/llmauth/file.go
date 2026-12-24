package llmauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"unicode"
)

// Larger than any key or token there is.
const maxTokenFile = 64 << 10

// File is the key or token in the file at this path. It is read for every
// request, so that one replaced by another program is used at once.
type File string

func (f File) Token(context.Context) (string, error) {
	if err := checkPath(string(f)); err != nil {
		return "", fmt.Errorf("cannot read the key file: %w", err)
	}
	// Before opening: a pipe would block.
	info, err := os.Stat(string(f))
	if err != nil {
		return "", fileError(err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("the key file is not a regular file")
	}
	file, err := os.Open(string(f))
	if err != nil {
		return "", fileError(err)
	}
	defer func() { _ = file.Close() }()
	contents, err := io.ReadAll(io.LimitReader(file, maxTokenFile+1))
	if err != nil {
		return "", fileError(err)
	}
	if len(contents) > maxTokenFile {
		return "", fmt.Errorf("the key file is larger than %d bytes", maxTokenFile)
	}
	// Some editors start a file with a byte order mark.
	token := strings.TrimSpace(strings.TrimPrefix(string(contents), "\ufeff"))
	switch {
	case token == "":
		return "", errors.New("the key file is empty")
	case strings.ContainsFunc(token, func(r rune) bool { return r > unicode.MaxASCII }):
		return "", errors.New("the key file holds a character that is not ASCII: save it as plain text, not UTF-16")
	case strings.ContainsFunc(token, unicode.IsControl):
		return "", errors.New("the key file holds more than one line or a control character")
	}
	return token, nil
}

func (File) Invalidate(string) {}

var errRemotePath = errors.New("a network or device path is refused: keep the file on this machine, and the config file too when the path is relative")

// NetworkOrDevicePath tells a path that starts as a UNC or Windows device path
// does, such as \\server\share. Opening one on another machine hands it this
// account's sign-in.
func NetworkOrDevicePath(path string) bool {
	slashed := strings.ReplaceAll(path, `\`, "/")
	return strings.HasPrefix(slashed, "//") || strings.HasPrefix(slashed, "/??/")
}

// checkPath refuses such a path, before anything touches it.
func checkPath(path string) error {
	if NetworkOrDevicePath(path) {
		return errRemotePath
	}
	return nil
}

// fileError says why without the path.
func fileError(err error) error {
	var path *fs.PathError
	if errors.As(err, &path) {
		return fmt.Errorf("cannot read the key file: %w", path.Err)
	}
	return errors.New("cannot read the key file")
}
