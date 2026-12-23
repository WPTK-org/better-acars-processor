package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/web"
)

// The pages and files of the web interface are in the binary (package web).
// They hold nothing of the user's, so ruleFor leaves them open: the login page
// has to load before anyone has a session. The data is behind /api.

// staticFile is one embedded file, ready to serve.
type staticFile struct {
	body []byte
	etag string
	kind string // the Content-Type
}

// contentTypes are written out, not asked of the operating system: on Windows
// the registry decides what ".js" is, and a wrong answer there would stop a
// module from loading.
var contentTypes = map[string]string{
	".html":  "text/html; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".mjs":   "text/javascript; charset=utf-8",
	".json":  "application/json",
	".svg":   "image/svg+xml",
	".woff2": "font/woff2",
	".txt":   "text/plain; charset=utf-8",
}

// staticFiles reads every embedded file once and keys it by its path in the
// embedded tree ("assets/js/api.js", "pages/login.html"). A strong ETag is the
// hash of the bytes, so a new binary changes it and nothing else does.
var staticFiles = sync.OnceValue(func() map[string]staticFile {
	files := map[string]staticFile{}
	err := fs.WalkDir(web.Files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := fs.ReadFile(web.Files, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		kind, ok := contentTypes[strings.ToLower(path.Ext(name))]
		if !ok {
			kind = "application/octet-stream"
		}
		files[name] = staticFile{body: body, etag: `"` + hex.EncodeToString(sum[:16]) + `"`, kind: kind}
		return nil
	})
	if err != nil {
		// The tree is compiled in: a failure to read it is a broken build.
		panic("web: " + err.Error())
	}
	return files
})

// serveStatic answers one embedded file: the type, the ETag, no-cache so a
// browser asks again each time and gets 304 while the bytes are the same.
// A Cache-Control the edge has already set (no-store for the login page) stays,
// and then there is no ETag.
func serveStatic(w http.ResponseWriter, r *http.Request, name string) {
	file, ok := staticFiles()[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	header := w.Header()
	header.Set("Content-Type", file.kind)
	if header.Get("Cache-Control") == "" {
		header.Set("Cache-Control", "no-cache")
	}
	// A page the edge marked no-store carries no ETag, so a browser cannot
	// revalidate it: ServeContent answers 304 only to an ETag it was given.
	if !hasDirective(header.Get("Cache-Control"), "no-store") {
		header.Set("ETag", file.etag)
	}
	// ServeContent answers If-None-Match with 304 and HEAD with no body. With no
	// modification time it adds no Last-Modified.
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(file.body))
}

// hasDirective reports whether a Cache-Control value holds the directive,
// whatever its case, spacing or company.
func hasDirective(value, directive string) bool {
	for _, part := range strings.Split(value, ",") {
		if strings.EqualFold(strings.TrimSpace(part), directive) {
			return true
		}
	}
	return false
}

// registerStatic adds the routes for the pages and assets. They are written
// out one by one because the route test reads the patterns from the source.
func (h *Host) registerStatic(mux *http.ServeMux) {
	page := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { serveStatic(w, r, "pages/"+name+".html") }
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/pipeline", http.StatusFound)
	})
	mux.HandleFunc("GET /pipeline", page("pipeline"))
	mux.HandleFunc("GET /replay", page("replay"))
	mux.HandleFunc("GET /messages", page("messages"))
	mux.HandleFunc("GET /settings", page("settings"))
	mux.HandleFunc("GET /login", page("login"))
	mux.HandleFunc("GET /assets/{path...}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("path")
		// Only a clean relative path names a file; a folder is not one.
		if name == "" || !fs.ValidPath(name) || strings.Contains(name, `\`) {
			http.NotFound(w, r)
			return
		}
		serveStatic(w, r, "assets/"+name)
	})
}
