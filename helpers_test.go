package main

// Shared test helpers. No test in this package may reach the internet:
// TestMain replaces the default HTTP transport with one that only lets
// loopback requests through.

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	log "github.com/sirupsen/logrus"
	"go.uber.org/goleak"
)

// Run `go test -update` to rewrite the golden files, then read the diff.
var update = flag.Bool("update", false, "rewrite golden files in testdata")

type guardTransport struct{ loopback http.RoundTripper }

func (g guardTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Hostname()
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return g.loopback.RoundTrip(r)
	}
	return nil, fmt.Errorf("tests must not reach the internet, tried %s", host)
}

func TestMain(m *testing.M) {
	http.DefaultTransport = guardTransport{loopback: http.DefaultTransport}
	flag.Parse()
	if !testing.Verbose() {
		log.SetOutput(io.Discard)
	}
	// Fails the run if a test leaves a goroutine behind.
	// The decoder's regular expression timeouts run a clock, which ends by
	// itself some seconds after the last match.
	goleak.VerifyTestMain(m, goleak.IgnoreAnyFunction("github.com/dlclark/regexp2/v2.runClock"))
}

// useConfig replaces the global config for one test.
func useConfig(t testing.TB, c Config) {
	t.Helper()
	old := config
	config = c
	applyDefaults(&config) // as a loaded config has them
	t.Cleanup(func() { config = old })
}

// openDB points the global db at the SQLite database at path through
// InitSQLite, as the program does. An empty path means in-memory.
func openDB(t testing.TB, path string) {
	t.Helper()
	oldConfig, oldDB, oldPath := config, db, sqlitePath
	t.Cleanup(func() { config, db, sqlitePath = oldConfig, oldDB, oldPath })
	config.ACARSProcessorSettings.Database = ACARSProcessorDatabaseConfig{
		Enabled:            path != "",
		Type:               "sqlite",
		SQLiteDatabasePath: path,
	}
	if err := InitSQLite(); err != nil {
		t.Fatalf("InitSQLite(%q): %s", path, err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	// Runs before the restore above, and before TempDir removal.
	t.Cleanup(func() {
		if err := sqlDB.Close(); err != nil {
			t.Error(err)
		}
	})
}

// newTestDB gives the test an empty in-memory database with the schema.
func newTestDB(t testing.TB) {
	t.Helper()
	openDB(t, "")
	if err := db.AutoMigrate(ACARSMessage{}, VDLM2Message{}); err != nil {
		t.Fatal(err)
	}
}

type fakeRequest struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Body   string
}

// fakeServer records every request it receives. It replies 200 and "{}"
// unless respond is set.
type fakeServer struct {
	*httptest.Server
	respond  http.HandlerFunc
	requests chan fakeRequest

	mu   sync.Mutex
	seen []fakeRequest
}

func newFakeServer(t testing.TB) *fakeServer {
	t.Helper()
	f := &fakeServer{requests: make(chan fakeRequest, 100)}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		req := fakeRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Header: r.Header.Clone(), Body: string(body)}
		f.mu.Lock()
		f.seen = append(f.seen, req)
		f.mu.Unlock()
		select {
		case f.requests <- req:
		default:
		}
		if f.respond != nil {
			f.respond(w, r)
			return
		}
		_, _ = io.WriteString(w, "{}")
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeServer) all() []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRequest(nil), f.seen...)
}

func decodeACARS(t testing.TB, data string) (m ACARSMessage) {
	t.Helper()
	if err := json.Unmarshal([]byte(data), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func decodeVDLM2(t testing.TB, data string) (m VDLM2Message) {
	t.Helper()
	if err := json.Unmarshal([]byte(data), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func readFile(t testing.TB, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// samples returns the input files in testdata/<kind>, without golden files.
func samples(t testing.TB, kind string) (paths []string) {
	t.Helper()
	all, err := filepath.Glob(filepath.Join("testdata", kind, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if !strings.HasSuffix(p, ".golden.json") {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		t.Fatalf("no samples in testdata/%s", kind)
	}
	return paths
}

// compareGolden compares got, as indented JSON, with the golden file.
func compareGolden(t testing.TB, golden string, got any) {
	t.Helper()
	b, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	if *update {
		if err := os.WriteFile(golden, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want := strings.ReplaceAll(readFile(t, golden), "\r\n", "\n")
	if string(b) != want {
		t.Errorf("%s differs, got:\n%s", golden, b)
	}
}

// writeLines is a file holding the lines, for a replay.
func writeLines(t testing.TB, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "saved.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// compiledPattern compiles a regex as loading the config does.
func compiledPattern(t *testing.T, pattern string) {
	t.Helper()
	if CompiledRegexes[pattern] == nil {
		CompiledRegexes[pattern] = regexp.MustCompile(pattern)
		t.Cleanup(func() { delete(CompiledRegexes, pattern) })
	}
}
