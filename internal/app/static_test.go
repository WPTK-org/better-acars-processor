package app_test

import (
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/web"
)

var strongETag = regexp.MustCompile(`^"[0-9a-f]{32}"$`)

func TestContentTypesAndETag(t *testing.T) {
	e := newAuthEnv(t)
	wantType := map[string]string{
		".html": "text/html; charset=utf-8", ".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8",
		".json": "application/json", ".svg": "image/svg+xml", ".woff2": "font/woff2", ".txt": "text/plain; charset=utf-8",
	}
	count := 0
	err := fs.WalkDir(web.Files, "assets", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		count++
		url := "/" + name
		w := e.do("GET", url, nil)
		if w.Code != http.StatusOK {
			t.Errorf("%s: %d", url, w.Code)
			return nil
		}
		ext := name[strings.LastIndex(name, "."):]
		if got := w.Header().Get("Content-Type"); got != wantType[ext] {
			t.Errorf("%s: Content-Type %q, want %q", url, got, wantType[ext])
		}
		etag := w.Header().Get("ETag")
		if !strongETag.MatchString(etag) {
			t.Errorf("%s: ETag %q is not a strong tag", url, etag)
		}
		if got := w.Header().Get("Cache-Control"); got != "no-cache" {
			t.Errorf("%s: Cache-Control %q", url, got)
		}
		if w.Header().Get("Content-Security-Policy") == "" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: the edge headers are missing: %v", url, w.Header())
		}
		want, _ := fs.ReadFile(web.Files, name)
		if w.Body.String() != string(want) {
			t.Errorf("%s: the body is not the embedded file", url)
		}
		// The same tag again gets 304 and no body; another tag gets the file.
		same := e.do("GET", url, nil, withHeader("If-None-Match", etag))
		if same.Code != http.StatusNotModified || same.Body.Len() != 0 {
			t.Errorf("%s: with its ETag %d, %d bytes", url, same.Code, same.Body.Len())
		}
		if same.Header().Get("ETag") != etag {
			t.Errorf("%s: a 304 lost its ETag", url)
		}
		if other := e.do("GET", url, nil, withHeader("If-None-Match", `"other"`)); other.Code != http.StatusOK {
			t.Errorf("%s: with another ETag %d", url, other.Code)
		}
		if head := e.do("HEAD", url, nil); head.Code != http.StatusOK || head.Body.Len() != 0 {
			t.Errorf("%s: HEAD %d, %d bytes", url, head.Code, head.Body.Len())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count < 15 {
		t.Errorf("only %d assets were checked", count)
	}
}

// The pages open without a session: the login page has to load before there is one.
func TestPagesAreOpen(t *testing.T) {
	e := newAuthEnv(t)
	for _, page := range []string{"pipeline", "replay", "messages", "settings", "login"} {
		w := e.do("GET", "/"+page, nil)
		if w.Code != http.StatusOK {
			t.Errorf("/%s: %d", page, w.Code)
			continue
		}
		if got := w.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Errorf("/%s: Content-Type %q", page, got)
		}
		if !strings.Contains(w.Body.String(), `data-page="`+page+`"`) {
			t.Errorf("/%s: not its page", page)
		}
		want := "no-cache"
		if page == "login" {
			want = "no-store" // the edge's rule for the login page stays
		}
		if got := w.Header().Get("Cache-Control"); got != want {
			t.Errorf("/%s: Cache-Control %q, want %q", page, got, want)
		}
		if !strongETag.MatchString(w.Header().Get("ETag")) {
			t.Errorf("/%s: ETag %q", page, w.Header().Get("ETag"))
		}
	}
	w := e.do("GET", "/", nil)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/pipeline" {
		t.Errorf("/: %d to %q", w.Code, w.Header().Get("Location"))
	}
	// A page takes no other method.
	if w := e.do("POST", "/pipeline", nil); w.Code == http.StatusOK {
		t.Errorf("POST /pipeline: %d", w.Code)
	}
}

func TestUnknownAssetsAre404(t *testing.T) {
	e := newAuthEnv(t)
	for _, url := range []string{
		"/assets/nope.js", "/assets/", "/assets", "/assets/js", "/assets/js/", "/assets/css/tokens.css/", "/assets/js/../js/api.js/x",
		"/assets/%2e%2e/pages/login.html", "/assets/js/..%2fapi.js", "/assets/js/%5capi.js", "/assets/pages/login.html", "/assets//js/api.js",
	} {
		w := e.do("GET", url, nil)
		if w.Code == http.StatusOK {
			t.Errorf("%s: 200", url)
		}
		if strings.Contains(w.Body.String(), "<script") {
			t.Errorf("%s: served a page: %d", url, w.Code)
		}
	}
	if w := e.do("GET", "/assets/nope.js", nil); w.Code != http.StatusNotFound {
		t.Errorf("an unknown asset: %d", w.Code)
	}
}
