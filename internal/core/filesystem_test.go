package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUpdateFileLeavesAnUnchangedFileAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if changed, err := UpdateFile(path, []byte("a")); err != nil || !changed {
		t.Fatalf("new file: changed %t, %v", changed, err)
	}
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if changed, err := UpdateFile(path, []byte("a")); err != nil || changed {
		t.Errorf("same contents: changed %t, %v", changed, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) {
		t.Error("an unchanged file was written")
	}
}

func TestUpdateFileReportsErrors(t *testing.T) {
	// A folder cannot be read as a file.
	if _, err := UpdateFile(t.TempDir(), []byte("a")); err == nil {
		t.Error("no error for a folder")
	}
}

// A wrong -c path must not run an empty config.
func TestLoadConfigMissingFile(t *testing.T) {
	useConfig(t, Config{})
	old := configFilePath
	t.Cleanup(func() { configFilePath = old })
	configFilePath = filepath.Join(t.TempDir(), "nope.yaml")
	_, err := LoadConfig()
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("error = %v, want not found", err)
	}
}
