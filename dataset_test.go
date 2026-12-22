package main

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// waitFor polls until ok, for work a dataset does in the background.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never:", what)
		}
	}
}

// Parses a file that holds "good ..." and refuses anything else.
func parseGood(path string) (*string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(string(b), "good") {
		return nil, errors.New("not good")
	}
	s := string(b)
	return &s, nil
}

func testSource(url string) datasetSource {
	return datasetSource{name: "test", url: url, cacheName: "test.txt", refresh: time.Hour, maxBytes: 20}
}

// A good download is kept; a failed, broken or oversized one changes nothing.
func TestDatasetKeepsTheOldCopy(t *testing.T) {
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{ReferenceDataDirectory: t.TempDir()}})
	reply, status := "good one", http.StatusOK
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` && status == http.StatusNotModified {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}
	d := startDataset(testSource(f.URL), parseGood)
	waitFor(t, "the first download", func() bool { return d.get() != nil })
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		reply  string
		status int
		ok     bool
	}{
		"error status": {"good two", http.StatusForbidden, false},
		"broken":       {"<html>", http.StatusOK, false},
		"too large":    {"good " + strings.Repeat("x", 100), http.StatusOK, false},
		"not modified": {"", http.StatusNotModified, true},
	} {
		reply, status = tc.reply, tc.status
		err := d.download(t.Context())
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
		if *d.get() != "good one" || readFile(t, d.path) != "good one" {
			t.Errorf("%s: the old copy was replaced", name)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(d.path), "*.tmp")); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
	// The next run has the copy before it has asked for anything.
	status = http.StatusInternalServerError
	before := len(f.all())
	again := startDataset(testSource(f.URL), parseGood)
	waitFor(t, "the saved copy", func() bool { return again.get() != nil })
	_ = again.Close()
	if got := len(f.all()); got != before {
		t.Errorf("a fresh copy was asked for again")
	}
}

func TestDatasetReadsAUsersFile(t *testing.T) {
	useConfig(t, Config{})
	file := filepath.Join(t.TempDir(), "mine.txt")
	if err := os.WriteFile(file, []byte("good mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := testSource("")
	source.file = file
	d := startDataset(source, parseGood)
	waitFor(t, "the file", func() bool { return d.get() != nil })
	_ = d.Close()
}

func TestDownloadsNeedHTTPS(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://example.invalid/a": true, "http://127.0.0.1:1/a": true, "http://localhost/a": true,
		"http://example.invalid/a": false, "file:///etc/passwd": false,
	} {
		if err := secureDownloadURL(address); (err == nil) != ok {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestBoundedReader(t *testing.T) {
	if b, err := io.ReadAll(&boundedReader{strings.NewReader("12345"), 5}); err != nil || len(b) != 5 {
		t.Errorf("at the limit: %q %v", b, err)
	}
	if _, err := io.ReadAll(&boundedReader{strings.NewReader("123456"), 5}); !errors.Is(err, errTooLarge) {
		t.Errorf("over the limit: %v", err)
	}
}

func TestRefTable(t *testing.T) {
	var table refTable
	table.add(0xABC123, "N-1.2", "second")
	table.add(0x000001, "", "no registration")
	table.add(0xABC000, "G-TEST", "first\nline")
	table.add(0, "D-NOHEX", "third")
	table.index()
	for _, tc := range []struct{ icao, reg, want string }{
		{"abc123", "", "second"}, {"", "n12", "second"}, {"FFFFFF", ".GTEST", "first line"},
		{"000001", "", "no registration"}, {"", "DNOHEX", "third"}, {"", "", ""}, {"", "N13", ""}, {"~BC123", "", ""},
	} {
		fields, _ := table.find(tc.icao, tc.reg)
		got := ""
		if len(fields) > 1 {
			got = fields[1]
		}
		if got != tc.want {
			t.Errorf("find(%q, %q) = %q, want %q", tc.icao, tc.reg, got, tc.want)
		}
	}
}

type countedData int

func (n *countedData) size() int { return int(*n) }

// A file with far fewer aircraft than the one in use is taken for a broken one.
func TestDatasetRefusesALargeShrink(t *testing.T) {
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{ReferenceDataDirectory: t.TempDir()}})
	reply := "100"
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, reply) }
	d := startDataset(testSource(f.URL), func(path string) (*countedData, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(string(b))
		return (*countedData)(&n), err
	})
	waitFor(t, "the first download", func() bool { return d.get() != nil })
	_ = d.Close()
	for _, tc := range []struct {
		reply string
		kept  countedData
	}{{"79", 100}, {"80", 80}, {"200", 200}} {
		reply = tc.reply
		err := d.download(t.Context())
		if *d.get() != tc.kept || readFile(t, d.path) != strconv.Itoa(int(tc.kept)) || (err == nil) != (tc.reply != "79") {
			t.Errorf("%s: %v, in use %d", tc.reply, err, *d.get())
		}
	}
}
