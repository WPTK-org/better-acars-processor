package main

// Shared test helpers. No test in this package may reach the internet:
// TestMain replaces the default HTTP transport with one that only lets
// loopback requests through.

import (
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	log "github.com/sirupsen/logrus"
)

type guardTransport struct{ loopback http.RoundTripper }

func (g guardTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Hostname()
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return g.loopback.RoundTrip(r)
	}
	// Message Prepare() looks up photos; answer that there are none.
	if host == "api.planespotters.net" {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(`{"photos":[]}`)),
			Request:    r,
		}, nil
	}
	return nil, fmt.Errorf("tests must not reach the internet, tried %s", host)
}

func TestMain(m *testing.M) {
	http.DefaultTransport = guardTransport{loopback: http.DefaultTransport}
	flag.Parse()
	if !testing.Verbose() {
		log.SetOutput(io.Discard)
	}
	os.Exit(m.Run())
}

// useConfig replaces the global config for one test.
func useConfig(t testing.TB, c Config) {
	t.Helper()
	old := config
	config = c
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
	t.Cleanup(func() { sqlDB.Close() })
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
		req := fakeRequest{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: string(body)}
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
		io.WriteString(w, "{}")
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeServer) all() []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRequest(nil), f.seen...)
}
