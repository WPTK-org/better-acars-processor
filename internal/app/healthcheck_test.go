package app_test

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestHealthURL(t *testing.T) {
	for address, want := range map[string]string{
		"127.0.0.1:8080": "http://127.0.0.1:8080/healthz",
		"localhost:8080": "http://localhost:8080/healthz",
		":8080":          "http://127.0.0.1:8080/healthz",
		"0.0.0.0:8080":   "http://127.0.0.1:8080/healthz",
		"[::]:8080":      "http://127.0.0.1:8080/healthz",
		"[::1]:8080":     "http://[::1]:8080/healthz",
		"10.0.0.5:80":    "http://10.0.0.5:80/healthz",
	} {
		got, err := app.HealthURL(address)
		if err != nil || got != want {
			t.Errorf("healthURL(%q) = %q, %v, want %q", address, got, err, want)
		}
	}
}

// Only a running program that says it is unhealthy, or does not answer on the
// configured address, fails the check.
func TestHealthcheck(t *testing.T) {
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			status = http.StatusNotFound
		}
		w.WriteHeader(status)
	}))
	defer server.Close()
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	nobody := closed.Addr().String()
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}

	testutil.UseConfig(t, config.Config{})
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	check := func(name, content string, want int) {
		t.Helper()
		config.Active = config.Config{}
		core.ConfigFilePath = filepath.Join(t.TempDir(), "config.yaml")
		if content != "" {
			if err := os.WriteFile(core.ConfigFilePath, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := app.Healthcheck(io.Discard); got != want {
			t.Errorf("%s: %d, want %d", name, got, want)
		}
	}
	on := func(address string) string {
		return "ACARSProcessorSettings: {HTTPServer: {Address: '" + address + "'}}\n"
	}
	check("healthy", on(server.Listener.Addr().String()), 0)
	status = http.StatusServiceUnavailable
	check("a source is down", on(server.Listener.Addr().String()), 1)
	check("no answer", on(nobody), 1)
	// Nothing says otherwise, so it asks the default address, where nobody is.
	if app.DefaultListen == nobody {
		t.Fatal("the default address is taken")
	}
	t.Setenv(app.ListenEnv, "off")
	check("the server is off", "Steps: []\n", 0)
	check("the server is off, no config to read", "", 0)
	// The variable wins over the file, and so does the flag.
	t.Setenv(app.ListenEnv, server.Listener.Addr().String())
	check("the variable wins", on(nobody), 1)
	status = http.StatusOK
	check("the variable wins, and is healthy", on(nobody), 0)
	t.Setenv(app.ListenEnv, nobody)
	oldFlag := app.ListenFlag
	t.Cleanup(func() { app.ListenFlag = oldFlag })
	app.ListenFlag = server.Listener.Addr().String()
	check("the flag wins", "", 0)
}

// With nothing set, as the container's HEALTHCHECK runs on a default install,
// it asks the default address: the file may be missing or say nothing of it.
func TestHealthcheckDefaultAddress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	testutil.UseConfig(t, config.Config{})
	oldPath, oldDefault, oldFlag := core.ConfigFilePath, app.DefaultListen, app.ListenFlag
	t.Cleanup(func() { core.ConfigFilePath, app.DefaultListen, app.ListenFlag = oldPath, oldDefault, oldFlag })
	t.Setenv(app.ListenEnv, "")
	app.ListenFlag = ""
	app.DefaultListen = server.Listener.Addr().String()
	for name, content := range map[string]string{"no file": "", "steps only": "Steps: []\n"} {
		core.ConfigFilePath = filepath.Join(t.TempDir(), "config.yaml")
		if content != "" {
			if err := os.WriteFile(core.ConfigFilePath, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := app.Healthcheck(io.Discard); got != 0 {
			t.Errorf("%s: %d with the default address answering", name, got)
		}
	}
	server.Close()
	if got := app.Healthcheck(io.Discard); got != 1 {
		t.Errorf("%d with nothing listening on the default address", got)
	}
}
