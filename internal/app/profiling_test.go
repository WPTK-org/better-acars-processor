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
	if settings.ProfilingPort != 0 {
		t.Errorf("the example turns profiling on (port %d)", settings.ProfilingPort)
	}

	s := profilingServer(6060)
	if s.Addr != "127.0.0.1:6060" || s.ReadHeaderTimeout == 0 {
		t.Errorf("address %q, header timeout %v", s.Addr, s.ReadHeaderTimeout)
	}
	if s.Handler == nil || reflect.ValueOf(s.Handler).Pointer() == reflect.ValueOf(http.DefaultServeMux).Pointer() {
		t.Fatal("profiling shares the default mux")
	}
	w := httptest.NewRecorder()
	s.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/debug/pprof/heap?debug=1", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "heap profile") {
		t.Errorf("heap: status %d", w.Code)
	}
}
