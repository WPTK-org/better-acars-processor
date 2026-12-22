package main

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"sync"
)

type JSONLinesReceiver struct {
	PublicPosting
	PublicationDelay
	// File each message is appended to, as one JSON object per line. It is made if it does not exist. A relative path to a new file starts at the config file's folder. The file is not rotated.
	Path string `jsonschema:"required" default:"./messages.jsonl"`
}

func (j JSONLinesReceiver) Name() string {
	return reflect.TypeOf(j).Name()
}

func (j JSONLinesReceiver) info() moduleInfo {
	return moduleInfo{block: "JSONLines", required: []string{"Path"}}
}

func (j JSONLinesReceiver) Configured() bool {
	return j.Path != ""
}

// jsonLinesKey is the file at a path.
type jsonLinesKey string

// jsonLinesFile is one open file, shared by every send to its path.
// shortcut: it grows for ever; rotate it here if that comes to matter.
type jsonLinesFile struct {
	lock sync.Mutex
	file *os.File
}

func (f *jsonLinesFile) Close() error {
	f.lock.Lock()
	defer f.lock.Unlock()
	if f.file == nil {
		return nil
	}
	err := f.file.Close()
	f.file = nil
	return err
}

// write appends line, opening the file if it is not open.
func (f *jsonLinesFile) write(path string, line []byte) (err error) {
	f.lock.Lock()
	defer f.lock.Unlock()
	if f.file == nil {
		f.file, err = os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
	}
	_, err = f.file.Write(line)
	return err
}

func (j JSONLinesReceiver) Send(s *store, d Delivery) (string, error) {
	var line bytes.Buffer
	encoder := json.NewEncoder(&line) // ends the line itself
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(d.Message); err != nil {
		return "", err
	}
	path := besideConfig(j.Path)
	file := keep(s, jsonLinesKey(path), func() *jsonLinesFile { return &jsonLinesFile{} })
	return "", file.write(path, line.Bytes())
}
