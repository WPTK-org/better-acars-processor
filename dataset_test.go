package main

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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

// Two steps that differ in IncludeOwner use one copy and one set of data, so
// that neither is left with an old one.
func TestOwnerStepsShareADataset(t *testing.T) {
	smallFiles(t)
	without := Config{ACARSProcessorSettings: ACARSProcessorSettings{ReferenceDataDirectory: t.TempDir()}}
	file := gzipped(t, "ABC123;N00001;C680;00;MADE UP JET;1999;A MADE UP PERSON;\n")
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(file) }
	plain := AircraftDBAnnotator{Enabled: true, URL: f.URL}
	owner := AircraftDBAnnotator{Enabled: true, URL: f.URL, IncludeOwner: true}
	without.Steps = []ProcessingStep{{Annotate: AnnotateStep{AircraftDB: plain}}, {Annotate: AnnotateStep{AircraftDB: owner}}}
	useConfig(t, without)
	s := newStore()
	defer s.close()
	startModules(s)
	if plain.data(s) != owner.data(s) {
		t.Fatal("two datasets write the same file")
	}
	waitFor(t, "the database", func() bool { return plain.data(s).get() != nil })
	for _, a := range []AircraftDBAnnotator{plain, owner} {
		got, _ := a.Annotate(s, refMessage("ABC123", ""))
		if _, ok := got[a.Name()+".Owner"]; ok != a.IncludeOwner {
			t.Errorf("IncludeOwner %v: the owner is there: %v", a.IncludeOwner, ok)
		}
	}

	faaWithout := FAAAnnotator{Enabled: true, URL: f.URL}
	faaOwner := FAAAnnotator{Enabled: true, URL: f.URL, IncludeOwner: true}
	config.Steps = []ProcessingStep{{Annotate: AnnotateStep{FAA: faaWithout}}, {Annotate: AnnotateStep{FAA: faaOwner}}}
	if faaWithout.data(s) != faaOwner.data(s) {
		t.Error("two FAA datasets write the same file")
	}
}

// A copy that cannot be read may only be unreadable for now: it is replaced by
// a good download, never just removed.
func TestDatasetKeepsAnUnreadableCopy(t *testing.T) {
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{ReferenceDataDirectory: t.TempDir()}})
	f := answers(t, http.StatusInternalServerError, "")
	source := testSource(f.URL)
	d := startDataset(source, parseGood)
	_ = d.Close()
	if err := os.WriteFile(d.path, []byte("odd"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := len(f.all())
	again := startDataset(source, parseGood)
	waitFor(t, "the download", func() bool { return len(f.all()) > before })
	_ = again.Close()
	if got := readFile(t, d.path); got != "odd" {
		t.Errorf("the copy: %q", got)
	}
}

// What an interrupted download left is removed, one that may still be running
// is not.
func TestDatasetSweepsAbandonedDownloads(t *testing.T) {
	dir := t.TempDir()
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{ReferenceDataDirectory: dir}})
	old, running := filepath.Join(dir, "download-1.tmp"), filepath.Join(dir, "download-2.tmp")
	for _, path := range []string{old, running} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	then := time.Now().Add(-3 * downloadTimeout)
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	f := answers(t, http.StatusInternalServerError, "")
	d := startDataset(testSource(f.URL), parseGood)
	waitFor(t, "the request", func() bool { return len(f.all()) > 0 })
	_ = d.Close()
	if exists(old) || !exists(running) {
		t.Errorf("old there: %v, running there: %v", exists(old), exists(running))
	}
}

// halting closes only once every one of its group has been told to stop.
type halting struct {
	group  *sync.WaitGroup
	halted sync.Once
}

func (h *halting) halt() { h.halted.Do(h.group.Done) }

func (h *halting) Close() error {
	h.halt()
	h.group.Wait()
	return nil
}

func TestStoreHaltsAllBeforeWaiting(t *testing.T) {
	s := newStore()
	group := &sync.WaitGroup{}
	group.Add(3)
	for i := range 3 {
		keep(s, i, func() *halting { return &halting{group: group} })
	}
	done := make(chan struct{})
	go func() { defer close(done); s.close() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("waited for one before telling the others")
	}
}

// Stopping does not wait for a file that takes forever to read.
func TestDatasetCloseIsBounded(t *testing.T) {
	useConfig(t, Config{})
	source := testSource("")
	source.file = filepath.Join(t.TempDir(), "mine.txt")
	if err := os.WriteFile(source.file, []byte("good"), 0o600); err != nil {
		t.Fatal(err)
	}
	reading, release := make(chan struct{}), make(chan struct{})
	d := startDataset(source, func(string) (*string, error) {
		close(reading)
		<-release
		return nil, errors.New("too late")
	})
	t.Cleanup(func() { close(release); <-d.done })
	<-reading
	closed := make(chan error)
	go func() { closed <- d.Close() }()
	select {
	case err := <-closed:
		if err == nil {
			t.Error("no error for a load that did not end")
		}
	case <-time.After(cancelGrace + 5*time.Second):
		t.Error("Close waited for the load")
	}
}
