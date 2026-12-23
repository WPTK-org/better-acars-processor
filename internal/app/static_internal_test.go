package app

import (
	"net/http/httptest"
	"testing"
)

// The rule is about the directive, not the exact header text: a value with
// more than one directive, in any case or spacing, still means no ETag.
func TestNoStoreDirectiveGetsNoETag(t *testing.T) {
	for _, value := range []string{"no-store", "no-store, max-age=0", "max-age=0,No-Store", "private , no-store", "  NO-STORE  "} {
		w := httptest.NewRecorder()
		w.Header().Set("Cache-Control", value)
		serveStatic(w, httptest.NewRequest("GET", "/login", nil), "pages/login.html")
		if got := w.Header().Get("ETag"); got != "" {
			t.Errorf("Cache-Control %q: ETag %q", value, got)
		}
	}
	for _, value := range []string{"", "no-cache", "max-age=60, no-store-not"} {
		w := httptest.NewRecorder()
		if value != "" {
			w.Header().Set("Cache-Control", value)
		}
		serveStatic(w, httptest.NewRequest("GET", "/login", nil), "pages/login.html")
		if got := w.Header().Get("ETag"); got == "" {
			t.Errorf("Cache-Control %q: no ETag", value)
		}
	}
}
