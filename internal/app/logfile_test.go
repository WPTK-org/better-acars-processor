package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A log file is added to, and one that has grown large is set aside first.
func TestOpenLogFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "program.log")
	write := func(text string) {
		t.Helper()
		f, err := openLogFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(text); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path, want string) {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("%s: %d bytes %.20q (%v), want %.20q", filepath.Base(path), len(got), got, err, want)
		}
	}
	write("one ")
	write("two")
	read(path, "one two")
	if err := os.Truncate(path, logFileLimit+1); err != nil {
		t.Fatal(err)
	}
	write("three")
	read(path, "three")
	if info, err := os.Stat(path + ".old"); err != nil || info.Size() != logFileLimit+1 {
		t.Errorf("the large log was not kept: %v", err)
	}
}
