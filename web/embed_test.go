package web

import (
	"encoding/json"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// These tests read the embedded tree, so they check what the binary ships.

func read(t *testing.T, name string) string {
	t.Helper()
	data, err := fs.ReadFile(Files, name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return string(data)
}

// files lists every embedded file whose name ends in one of the suffixes.
func files(t *testing.T, suffixes ...string) []string {
	t.Helper()
	var names []string
	err := fs.WalkDir(Files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		for _, s := range suffixes {
			if strings.HasSuffix(name, s) {
				names = append(names, name)
				break
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(names) == 0 {
		t.Fatalf("no embedded file ends in %q", suffixes)
	}
	return names
}

// pageRoutes are the addresses the program serves a page at.
var pageRoutes = []string{"/pipeline", "/replay", "/messages", "/settings", "/login"}

var (
	scriptTag = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script>`)
	anyTag    = regexp.MustCompile(`(?s)<[a-zA-Z][^>]*>`)
	badAttr   = regexp.MustCompile(`(?i)\s(on[a-z]+|style)\s*=`)
)

// A page runs no inline code and carries no inline style: the content
// security policy would refuse it, and so should the tree.
func TestPagesHaveNoInlineCode(t *testing.T) {
	for _, name := range files(t, ".html") {
		html := read(t, name)
		scripts := scriptTag.FindAllStringSubmatch(html, -1)
		if len(scripts) == 0 {
			t.Errorf("%s: no script at all", name)
		}
		for _, m := range scripts {
			if !regexp.MustCompile(`(?i)\ssrc\s*=`).MatchString(m[1]) {
				t.Errorf("%s: a script with no src: %q", name, m[0])
			}
			if strings.TrimSpace(m[2]) != "" {
				t.Errorf("%s: a script with a body: %q", name, m[2])
			}
		}
		if regexp.MustCompile(`(?i)<style\b`).MatchString(html) {
			t.Errorf("%s: a style element", name)
		}
		for _, tag := range anyTag.FindAllString(html, -1) {
			if badAttr.MatchString(tag) {
				t.Errorf("%s: an inline handler or style attribute in %s", name, tag)
			}
		}
		if strings.Contains(strings.ToLower(html), "javascript:") {
			t.Errorf("%s: a javascript: address", name)
		}
		// The theme runs before the first paint, so it is the first script, and a plain one.
		first := scripts[0][1]
		if !strings.Contains(first, `src="/assets/js/theme.js"`) || regexp.MustCompile(`(?i)\b(type|defer|async)\b`).MatchString(first) {
			t.Errorf("%s: the first script must be theme.js, plain: %q", name, first)
		}
	}
}

// The scripts write text with textContent and build elements node by node.
// Anything that parses markup or runs a string is a way to run an attacker's text.
func TestNoHTMLSinks(t *testing.T) {
	sinks := []string{
		"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "createContextualFragment",
		"setHTMLUnsafe", "parseHTMLUnsafe", "DOMParser", "srcdoc", "eval(", "new Function", "importScripts",
		`setAttribute("style"`, `setAttribute('style'`, "javascript:",
	}
	for _, name := range files(t, ".js") {
		src := read(t, name)
		for _, sink := range sinks {
			if strings.Contains(src, sink) {
				t.Errorf("%s uses %s", name, sink)
			}
		}
		if m := regexp.MustCompile(`setAttribute\(\s*["']on`).FindString(src); m != "" {
			t.Errorf("%s sets an event attribute: %s", name, m)
		}
	}
}

var (
	cssURL    = regexp.MustCompile(`url\(\s*["']?([^"')]+)["']?\s*\)`)
	cssImport = regexp.MustCompile(`@import\s+(?:url\()?\s*["']([^"']+)["']`)
	htmlRef   = regexp.MustCompile(`(?i)\b(?:href|src)\s*=\s*["']([^"']*)["']`)
	// An attribute value with no quotes at all would escape htmlRef, so the pages may not have one.
	htmlUnquoted = regexp.MustCompile(`(?i)\b(?:href|src)\s*=\s*[^\s"'>]`)
	// jsImport reads an import written on one line, as every script here writes it: a specifier list that spans lines
	// is not matched, and the import test below would not see it.
	jsImport = regexp.MustCompile(`(?m)(?:^|\s)(?:import|export)\b[^'"\n;]*?\bfrom\s*["']([^"']+)["']|(?m)^\s*import\s*["']([^"']+)["']|import\(\s*["']([^"']+)["']\s*\)`)
	jsAsset  = regexp.MustCompile(`["'](/assets/[^"'?#\s]*)(?:#[^"']*)?["']`)
	jsIcon   = regexp.MustCompile(`\bicon\(([^)]*)\)`)
	// jsIconTable finds the names that reach icon() through a table: the icon of an entry of MARKS, and all of KIND_ICON.
	jsIconTable = regexp.MustCompile(`\bicon:\s*("[^"]*")|\bKIND_ICON = Object\.freeze\(\{([^}]*)\}`)
	quoted      = regexp.MustCompile(`"([a-z][a-z0-9-]*)"`)
)

func exists(name string) bool {
	info, err := fs.Stat(Files, name)
	return err == nil && !info.IsDir()
}

// resolveAddress turns an address found in a page into the embedded file it
// names ("" when it is a page route, which the program serves itself).
func resolveAddress(t *testing.T, from, ref string) (file string, ok bool) {
	t.Helper()
	ref, _, _ = strings.Cut(ref, "#")
	ref, _, _ = strings.Cut(ref, "?")
	if ref == "" {
		return "", true // a fragment-only link
	}
	if slices.Contains(pageRoutes, ref) {
		return "", true
	}
	if rest, found := strings.CutPrefix(ref, "/assets/"); found {
		return "assets/" + rest, exists("assets/" + rest)
	}
	return "", false
}

// Every reference in a page, a style sheet or a script names a file that is in the binary.
func TestAssetReferencesResolve(t *testing.T) {
	for _, name := range files(t, ".html") {
		if m := htmlUnquoted.FindString(read(t, name)); m != "" {
			t.Errorf("%s: an address with no quotes: %q", name, m)
		}
		for _, m := range htmlRef.FindAllStringSubmatch(read(t, name), -1) {
			// data:, is the empty icon: it stops the browser asking for /favicon.ico, which the program does not serve.
			if m[1] == "data:," {
				continue
			}
			if !strings.HasPrefix(m[1], "/") && !strings.HasPrefix(m[1], "#") {
				t.Errorf("%s: %q is not an absolute path or a fragment", name, m[1])
				continue
			}
			if _, ok := resolveAddress(t, name, m[1]); !ok {
				t.Errorf("%s: %q names nothing", name, m[1])
			}
		}
	}
	for _, name := range files(t, ".css") {
		css := read(t, name)
		refs := cssURL.FindAllStringSubmatch(css, -1)
		refs = append(refs, cssImport.FindAllStringSubmatch(css, -1)...)
		for _, m := range refs {
			if strings.HasPrefix(m[1], "data:") {
				continue
			}
			target := path.Join(path.Dir(name), m[1])
			if !exists(target) {
				t.Errorf("%s: %q does not resolve (%s)", name, m[1], target)
			}
		}
	}
	for _, name := range files(t, ".js") {
		js := read(t, name)
		for _, m := range jsImport.FindAllStringSubmatch(js, -1) {
			ref := m[1] + m[2] + m[3]
			if !strings.HasPrefix(ref, "./") && !strings.HasPrefix(ref, "../") {
				t.Errorf("%s: import %q is not relative", name, ref)
				continue
			}
			if target := path.Join(path.Dir(name), ref); !exists(target) {
				t.Errorf("%s: import %q does not resolve (%s)", name, ref, target)
			}
		}
		for _, m := range jsAsset.FindAllStringSubmatch(js, -1) {
			if _, ok := resolveAddress(t, name, m[1]); !ok {
				t.Errorf("%s: %q names nothing", name, m[1])
			}
		}
	}
}

// An icon a script asks for is a symbol of the sprite, and the sprite holds no
// symbol with a duplicate name.
func TestIconsExist(t *testing.T) {
	sprite := read(t, "assets/icons.svg")
	symbols := map[string]bool{}
	for _, m := range regexp.MustCompile(`<symbol id="i-([a-z0-9-]+)"`).FindAllStringSubmatch(sprite, -1) {
		if symbols[m[1]] {
			t.Errorf("icons.svg has i-%s twice", m[1])
		}
		symbols[m[1]] = true
	}
	tables := 0
	for _, name := range files(t, ".js") {
		text := read(t, name)
		found := jsIconTable.FindAllStringSubmatch(text, -1)
		tables += len(found)
		for _, m := range append(jsIcon.FindAllStringSubmatch(text, -1), found...) {
			for _, q := range quoted.FindAllStringSubmatch(strings.Join(m[1:], ""), -1) {
				if !symbols[q[1]] {
					t.Errorf("%s asks for icon %q, which icons.svg does not have", name, q[1])
				}
			}
		}
	}
	if tables < 2 {
		t.Error("MARKS and KIND_ICON were not found")
	}
}

// Nothing loads from another site: the content security policy would refuse it,
// and a page that worked only with a network would be wrong anyway.
func TestNoExternalURLs(t *testing.T) {
	// Two names that are not fetched: the SVG namespace, and the base a script
	// parses an address against.
	allowed := []string{"http://www.w3.org/2000/svg", "http://bap.invalid"}
	external := regexp.MustCompile(`(?i)(?:https?:)?//[a-z0-9.-]+\.[a-z]{2,}[^\s"')]*|https?://[^\s"')]+`)
	for _, name := range files(t, ".html", ".css", ".js", ".svg", ".json") {
		text := read(t, name)
		for _, m := range external.FindAllString(text, -1) {
			if slices.ContainsFunc(allowed, func(a string) bool { return strings.HasPrefix(m, a) }) {
				continue
			}
			t.Errorf("%s names another site: %s", name, m)
		}
	}
}

// labels.json is the words of the interface: it must parse, and keep the
// sections the pages read.
func TestLabelsParse(t *testing.T) {
	var labels map[string]json.RawMessage
	if err := json.Unmarshal([]byte(read(t, "assets/labels.json")), &labels); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"version", "login", "errors", "labels", "hints", "groups", "whenEmpty", "summary", "reasons", "validation", "warnings"} {
		if _, ok := labels[key]; !ok {
			t.Errorf("labels.json has no %q", key)
		}
	}
}
