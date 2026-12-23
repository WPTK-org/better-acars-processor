package receivers

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"sync"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

type JSONLinesReceiver struct {
	core.PublicPosting
	core.PublicationDelay
	// File each message is appended to, as one JSON object per line. It is made if it does not exist. A relative path to a new file starts at the config file's folder. The file is not rotated, and it is held open: restart after moving or deleting it.
	Path string `jsonschema:"required" default:"./messages.jsonl" path:"true" writes:"true"`
}

func (j JSONLinesReceiver) Name() string {
	return reflect.TypeOf(j).Name()
}

func (j JSONLinesReceiver) Info() core.ModuleInfo {
	return core.ModuleInfo{Block: "JSONLines", Required: []string{"Path"}}
}

func (j JSONLinesReceiver) Configured() bool {
	return j.Path != ""
}

// JSONLinesKey is the file at a path.
type JSONLinesKey string

// JSONLinesFile is one open file, shared by every send to its path.
// shortcut: it grows for ever; rotate it here if that comes to matter.
type JSONLinesFile struct {
	lock sync.Mutex
	File *os.File
}

func (f *JSONLinesFile) Close() error {
	f.lock.Lock()
	defer f.lock.Unlock()
	if f.File == nil {
		return nil
	}
	err := f.File.Close()
	f.File = nil
	return err
}

// write appends line, opening the file if it is not open.
func (f *JSONLinesFile) write(path string, line []byte) (err error) {
	f.lock.Lock()
	defer f.lock.Unlock()
	if f.File == nil {
		if f.File, err = openLines(path); err != nil {
			return err
		}
	}
	if _, err = f.File.Write(line); err != nil {
		// Opened again for the next one.
		_ = f.File.Close()
		f.File = nil
	}
	return err
}

// openLines opens path to append to, ending a line that was left cut off.
func openLines(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if cutOff(path) {
		if _, err := file.Write([]byte{'\n'}); err != nil {
			return nil, errors.Join(err, file.Close())
		}
	}
	return file, nil
}

// cutOff tells whether path holds text that does not end in a newline. A pipe or
// a device is not read, and a file that cannot be read counts as whole.
func cutOff(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	last := []byte{0}
	_, err = file.ReadAt(last, info.Size()-1)
	return err == nil && last[0] != '\n'
}

func (j JSONLinesReceiver) Send(s *core.Store, d core.Delivery) (string, error) {
	var line bytes.Buffer
	encoder := json.NewEncoder(&line) // ends the line itself
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(d.Message); err != nil {
		return "", err
	}
	path := core.BesideConfig(j.Path)
	file := core.Keep(s, JSONLinesKey(path), func() *JSONLinesFile { return &JSONLinesFile{} })
	return "", file.write(path, line.Bytes())
}
