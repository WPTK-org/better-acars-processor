package signin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func testManager(t *testing.T, handler http.HandlerFunc) *Manager {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	path := filepath.Join(t.TempDir(), "signin.json")
	if err := os.WriteFile(path, []byte(`{"chatgpt":{"client_id":"made-up","refresh_token":"made-up-refresh",
"scope":"chatgpt.tokens.use.direct"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return &Manager{
		Path: path, HTTP: server.Client(), Endpoints: Endpoints{ChatGPTToken: server.URL},
		Write: func(path string, data []byte) error { return os.WriteFile(path, data, 0o600) },
	}
}

// The time the caller had, much of it perhaps spent waiting for the lock, does
// not end a renewal that is under way: the refresh token may be spent by then.
func TestRefreshHasItsOwnTime(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	m := testManager(t, func(w http.ResponseWriter, _ *http.Request) {
		cancel()
		select {
		case <-release:
		case <-t.Context().Done():
		}
		_, _ = w.Write([]byte(`{"access_token":"made-up-access","refresh_token":"made-up-next","expires_in":3600}`))
	})
	go func() {
		<-ctx.Done()
		close(release)
	}()
	s := &source{m: m, provider: ChatGPT}
	if token, _, err := s.fetch(ctx); token != "made-up-access" || err != nil {
		t.Errorf("%q %v", token, err)
	}
}

func TestFolderIsSyncedAfterAWrite(t *testing.T) {
	var synced []string
	old := syncDir
	syncDir = func(dir string) { synced = append(synced, dir); old(dir) }
	t.Cleanup(func() { syncDir = old })
	m := testManager(t, func(http.ResponseWriter, *http.Request) {})
	if err := m.save(&file{}); err != nil {
		t.Fatal(err)
	}
	if len(synced) != 1 || synced[0] != filepath.Dir(m.Path) {
		t.Errorf("%q on %s", synced, runtime.GOOS)
	}
}
