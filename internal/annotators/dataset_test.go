package annotators_test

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

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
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

func testSource(url string) annotators.DatasetSource {
	return annotators.DatasetSource{Name: "test", URL: url, CacheName: "test.txt", Refresh: time.Hour, MaxBytes: 20}
}

// A good download is kept; a failed, broken or oversized one changes nothing.
func TestDatasetKeepsTheOldCopy(t *testing.T) {
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{ReferenceDataDirectory: t.TempDir()}})
	reply, status := "good one", http.StatusOK
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` && status == http.StatusNotModified {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}
	d := annotators.StartDataset(testSource(f.URL), parseGood)
	waitFor(t, "the first download", func() bool { return d.Get() != nil })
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
		err := d.Download(t.Context())
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
		if *d.Get() != "good one" || testutil.ReadFile(t, d.Path) != "good one" {
			t.Errorf("%s: the old copy was replaced", name)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(d.Path), "*.tmp")); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
	// The next run has the copy before it has asked for anything.
	status = http.StatusInternalServerError
	before := len(f.All())
	again := annotators.StartDataset(testSource(f.URL), parseGood)
	waitFor(t, "the saved copy", func() bool { return again.Get() != nil })
	_ = again.Close()
	if got := len(f.All()); got != before {
		t.Errorf("a fresh copy was asked for again")
	}
}

func TestDatasetReadsAUsersFile(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	file := filepath.Join(t.TempDir(), "mine.txt")
	if err := os.WriteFile(file, []byte("good mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := testSource("")
	source.File = file
	d := annotators.StartDataset(source, parseGood)
	waitFor(t, "the file", func() bool { return d.Get() != nil })
	_ = d.Close()
}

func TestDownloadsNeedHTTPS(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://example.invalid/a": true, "http://127.0.0.1:1/a": true, "http://localhost/a": true,
		"http://example.invalid/a": false, "file:///etc/passwd": false,
	} {
		if err := annotators.SecureDownloadURL(address); (err == nil) != ok {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestBoundedReader(t *testing.T) {
	if b, err := io.ReadAll(&annotators.BoundedReader{R: strings.NewReader("12345"), Limit: 5}); err != nil || len(b) != 5 {
		t.Errorf("at the limit: %q %v", b, err)
	}
	if _, err := io.ReadAll(&annotators.BoundedReader{R: strings.NewReader("123456"), Limit: 5}); !errors.Is(err, annotators.ErrTooLarge) {
		t.Errorf("over the limit: %v", err)
	}
}

func TestRefTable(t *testing.T) {
	var table annotators.RefTable
	table.Add(0xABC123, "N-1.2", "second")
	table.Add(0x000001, "", "no registration")
	table.Add(0xABC000, "G-TEST", "first\nline")
	table.Add(0, "D-NOHEX", "third")
	table.Index()
	for _, tc := range []struct{ icao, reg, want string }{
		{"abc123", "", "second"}, {"", "n12", "second"}, {"FFFFFF", ".GTEST", "first line"},
		{"000001", "", "no registration"}, {"", "DNOHEX", "third"}, {"", "", ""}, {"", "N13", ""}, {"~BC123", "", ""},
	} {
		fields, _ := table.Find(tc.icao, tc.reg)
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

func (n *countedData) Size() int { return int(*n) }

// A file with far fewer aircraft than the one in use is taken for a broken one.
func TestDatasetRefusesALargeShrink(t *testing.T) {
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{ReferenceDataDirectory: t.TempDir()}})
	reply := "100"
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, reply) }
	d := annotators.StartDataset(testSource(f.URL), func(path string) (*countedData, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(string(b))
		return (*countedData)(&n), err
	})
	waitFor(t, "the first download", func() bool { return d.Get() != nil })
	_ = d.Close()
	for _, tc := range []struct {
		reply string
		kept  countedData
	}{{"79", 100}, {"80", 80}, {"200", 200}} {
		reply = tc.reply
		err := d.Download(t.Context())
		if *d.Get() != tc.kept || testutil.ReadFile(t, d.Path) != strconv.Itoa(int(tc.kept)) || (err == nil) != (tc.reply != "79") {
			t.Errorf("%s: %v, in use %d", tc.reply, err, *d.Get())
		}
	}
}

// Two steps that differ in IncludeOwner use one copy and one set of data, so
// that neither is left with an old one.
func TestOwnerStepsShareADataset(t *testing.T) {
	smallFiles(t)
	without := config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{ReferenceDataDirectory: t.TempDir()}}
	file := gzipped(t, "ABC123;N00001;C680;00;MADE UP JET;1999;A MADE UP PERSON;\n")
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(file) }
	plain := annotators.AircraftDBAnnotator{Enabled: true, URL: f.URL}
	owner := annotators.AircraftDBAnnotator{Enabled: true, URL: f.URL, IncludeOwner: true}
	without.Steps = []config.ProcessingStep{{Annotate: annotators.AnnotateStep{AircraftDB: plain}}, {Annotate: annotators.AnnotateStep{AircraftDB: owner}}}
	testutil.UseConfig(t, without)
	s := core.NewStore()
	defer s.Close()
	app.StartModules(s)
	if plain.Data(s) != owner.Data(s) {
		t.Fatal("two datasets write the same file")
	}
	waitFor(t, "the database", func() bool { return plain.Data(s).Get() != nil })
	for _, a := range []annotators.AircraftDBAnnotator{plain, owner} {
		got, _ := a.Annotate(s, refMessage("ABC123", ""))
		if _, ok := got[a.Name()+".Owner"]; ok != a.IncludeOwner {
			t.Errorf("IncludeOwner %v: the owner is there: %v", a.IncludeOwner, ok)
		}
	}

	faaWithout := annotators.FAAAnnotator{Enabled: true, URL: f.URL}
	faaOwner := annotators.FAAAnnotator{Enabled: true, URL: f.URL, IncludeOwner: true}
	config.Active.Steps = []config.ProcessingStep{{Annotate: annotators.AnnotateStep{FAA: faaWithout}}, {Annotate: annotators.AnnotateStep{FAA: faaOwner}}}
	if faaWithout.Data(s) != faaOwner.Data(s) {
		t.Error("two FAA datasets write the same file")
	}
}

// A copy that cannot be read may only be unreadable for now: it is replaced by
// a good download, never just removed.
func TestDatasetKeepsAnUnreadableCopy(t *testing.T) {
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{ReferenceDataDirectory: t.TempDir()}})
	f := testutil.Answers(t, http.StatusInternalServerError, "")
	source := testSource(f.URL)
	d := annotators.StartDataset(source, parseGood)
	_ = d.Close()
	if err := os.WriteFile(d.Path, []byte("odd"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := len(f.All())
	again := annotators.StartDataset(source, parseGood)
	waitFor(t, "the download", func() bool { return len(f.All()) > before })
	_ = again.Close()
	if got := testutil.ReadFile(t, d.Path); got != "odd" {
		t.Errorf("the copy: %q", got)
	}
}

// What an interrupted download left is removed, one that may still be running
// is not.
func TestDatasetSweepsAbandonedDownloads(t *testing.T) {
	dir := t.TempDir()
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{ReferenceDataDirectory: dir}})
	old, running := filepath.Join(dir, "download-1.tmp"), filepath.Join(dir, "download-2.tmp")
	for _, path := range []string{old, running} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	then := time.Now().Add(-3 * annotators.DownloadTimeout)
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	f := testutil.Answers(t, http.StatusInternalServerError, "")
	d := annotators.StartDataset(testSource(f.URL), parseGood)
	waitFor(t, "the request", func() bool { return len(f.All()) > 0 })
	_ = d.Close()
	if core.Exists(old) || !core.Exists(running) {
		t.Errorf("old there: %v, running there: %v", core.Exists(old), core.Exists(running))
	}
}

// halting closes only once every one of its group has been told to stop.
type halting struct {
	group  *sync.WaitGroup
	halted sync.Once
}

func (h *halting) Halt() { h.halted.Do(h.group.Done) }

func (h *halting) Close() error {
	h.Halt()
	h.group.Wait()
	return nil
}

func TestStoreHaltsAllBeforeWaiting(t *testing.T) {
	s := core.NewStore()
	group := &sync.WaitGroup{}
	group.Add(3)
	for i := range 3 {
		core.Keep(s, i, func() *halting { return &halting{group: group} })
	}
	done := make(chan struct{})
	go func() { defer close(done); s.Close() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("waited for one before telling the others")
	}
}

// Stopping does not wait for a file that takes forever to read.
func TestDatasetCloseIsBounded(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	source := testSource("")
	source.File = filepath.Join(t.TempDir(), "mine.txt")
	if err := os.WriteFile(source.File, []byte("good"), 0o600); err != nil {
		t.Fatal(err)
	}
	reading, release := make(chan struct{}), make(chan struct{})
	d := annotators.StartDataset(source, func(string) (*string, error) {
		close(reading)
		<-release
		return nil, errors.New("too late")
	})
	t.Cleanup(func() { close(release); <-d.Done })
	<-reading
	closed := make(chan error)
	go func() { closed <- d.Close() }()
	select {
	case err := <-closed:
		if err == nil {
			t.Error("no error for a load that did not end")
		}
	case <-time.After(core.CancelGrace + 5*time.Second):
		t.Error("Close waited for the load")
	}
}
