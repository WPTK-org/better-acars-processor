package app

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/mcuadros/go-defaults"
)

// Profiling is off in the example config, and has its own server and mux on
// this machine only.
func TestProfilingServer(t *testing.T) {
	var settings core.ACARSProcessorSettings
	defaults.SetDefaults(&settings)
	if settings.ProfilingPort != 0 { //nolint:staticcheck // exercises the deprecated key, which still works
		t.Errorf("the example turns profiling on (port %d)", settings.ProfilingPort) //nolint:staticcheck // exercises the deprecated key, which still works
	}

	s := profilingServer(6060)
	if s.Addr != "127.0.0.1:6060" || s.ReadHeaderTimeout == 0 {
		t.Errorf("address %q, header timeout %v", s.Addr, s.ReadHeaderTimeout)
	}
	if s.Handler == nil || reflect.ValueOf(s.Handler).Pointer() == reflect.ValueOf(http.DefaultServeMux).Pointer() {
		t.Fatal("profiling shares the default mux")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/debug/pprof/heap?debug=1", nil)
	r.Host = "127.0.0.1:6060"
	s.Handler.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "heap profile") {
		t.Errorf("heap: status %d", w.Code)
	}
}

// A request whose Host is not a loopback name, as from a page using DNS
// rebinding, is refused before the profiler sees it.
func TestProfilingRefusesForeignHost(t *testing.T) {
	s := profilingServer(6060)
	for host, want := range map[string]int{
		"127.0.0.1:6060": http.StatusOK, "localhost:6060": http.StatusOK, "[::1]:6060": http.StatusOK,
		"evil.example:6060": http.StatusForbidden, "192.0.2.1:6060": http.StatusForbidden, "": http.StatusForbidden,
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/debug/pprof/cmdline", nil)
		r.Host = host
		s.Handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("Host %q: %d, want %d", host, w.Code, want)
		}
	}
}
