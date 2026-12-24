package app_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"github.com/WPTK-org/better-acars-processor/v3/web"
)

const (
	localClient = "127.0.0.1:4000"
	testHost    = "bap.test" // the name the helpers use, which setup allows
)

// signedInEnv is a Host whose password is set and whose first session is
// signed in on testHost.
func signedInEnv(t *testing.T) (*authEnv, *http.Cookie) {
	t.Helper()
	e := newAuthEnv(t)
	return e, e.setUp()
}

// loginRefusal reports whether w is the answer of the gate to a request with no session.
func loginRefusal(t *testing.T, w *httptest.ResponseRecorder) bool {
	t.Helper()
	return w.Code == http.StatusUnauthorized && errorCode(t, w) == "login"
}

// fresh signs in again, for a route that ends the session it is sent with.
func (e *authEnv) fresh() *http.Cookie { return sessionCookie(e.t, e.login(goodPassword)) }

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct{ Error string }
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return body.Error
}

func TestHostAllowlist421(t *testing.T) {
	e, cookie := signedInEnv(t)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/metrics"}, {"GET", "/healthz"}, {"POST", "/api/login"}, {"GET", "/api/session"}, {"GET", "/api/messages"},
	} {
		for _, host := range []string{"evil.example", "evil.example:15580", "192.0.2.1.evil.example", "", "bap.test.evil.example"} {
			w := e.do(tc.method, tc.path, nil, onHost(host), withCookie(cookie), from(localClient))
			if w.Code != http.StatusMisdirectedRequest {
				t.Errorf("%s %s, Host %q: %d, want 421", tc.method, tc.path, host, w.Code)
			}
		}
	}
	// What is always allowed, and what was learned at setup.
	for _, host := range []string{"127.0.0.1:15580", "[::1]:15580", "[fe80::1%25eth0]", "LocalHost", "localhost:1", "10.1.2.3", "bap.test", "BAP.test:443", "bap.test."} {
		if w := e.do("GET", "/api/session", nil, onHost(host)); w.Code != http.StatusOK {
			t.Errorf("Host %q: %d, want 200", host, w.Code)
		}
	}
	if names := app.AlwaysAllowedNames(); len(names) < 1 || names[0] != "localhost" {
		t.Fatalf("always allowed: %q", names)
	}
	for _, host := range app.AlwaysAllowedNames() {
		if w := e.do("GET", "/api/session", nil, onHost(host)); w.Code != http.StatusOK {
			t.Errorf("the machine's name %q: %d", host, w.Code)
		}
	}
}

// Before a password exists the pages, the state and setup answer to any name,
// so a tunnel's name is learned at setup; nothing else does.
func TestHostAllowlistBeforeSetup(t *testing.T) {
	e := newAuthEnv(t)
	if w := e.do("GET", "/api/session", nil, onHost("tunnel.example")); w.Code != http.StatusOK {
		t.Errorf("/api/session: %d", w.Code)
	}
	if w := e.do("HEAD", "/api/session", nil, onHost("tunnel.example")); w.Code != http.StatusOK {
		t.Errorf("HEAD /api/session: %d", w.Code)
	}
	for _, path := range []string{"/", "/pipeline", "/login", "/assets/app.js"} {
		if w := e.do("GET", path, nil, onHost("tunnel.example")); w.Code == http.StatusMisdirectedRequest {
			t.Errorf("%s: 421 before setup", path)
		}
	}
	for _, tc := range []struct{ method, path string }{{"GET", "/healthz"}, {"GET", "/metrics"}, {"POST", "/api/login"}, {"GET", "/api/messages"}, {"POST", "/api/access"}} {
		if w := e.do(tc.method, tc.path, nil, onHost("tunnel.example")); w.Code != http.StatusMisdirectedRequest {
			t.Errorf("%s %s: %d, want 421", tc.method, tc.path, w.Code)
		}
	}
	e.setUp(onHost("tunnel.example"))
	if hosts := e.a.AllowedHosts(); len(hosts) != 1 || hosts[0] != "tunnel.example" {
		t.Errorf("allowed hosts %q", hosts)
	}
	// Now it is an ordinary allowed name, and others are refused.
	if w := e.do("GET", "/api/session", nil, onHost("tunnel.example")); w.Code != http.StatusOK {
		t.Errorf("learned name: %d", w.Code)
	}
	if w := e.do("GET", "/api/session", nil, onHost("other.example")); w.Code != http.StatusMisdirectedRequest {
		t.Errorf("other name after setup: %d", w.Code)
	}
}

// A file that cannot be used does not open the pages to other names.
func TestHostAllowlistWhenSetupBlocked(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/auth.json", []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := openAuthEnv(t, dir)
	if w := e.do("GET", "/api/session", nil, onHost("evil.example")); w.Code != http.StatusMisdirectedRequest {
		t.Errorf("a blocked setup answered a foreign name: %d", w.Code)
	}
	if w := e.do("GET", "/api/session", nil, onHost("127.0.0.1")); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "setup_blocked") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestSecFetchSiteOnGets(t *testing.T) {
	e, cookie := signedInEnv(t)
	for _, path := range []string{"/api/messages", "/api/events", "/api/status", "/api/access", "/api/session"} {
		for site, want := range map[string]int{"cross-site": 403, "same-site": 403, "bogus": 403, "same-origin": 0, "none": 0, "": 0} {
			w := e.do("GET", path, nil, withCookie(cookie), withHeader("Sec-Fetch-Site", site))
			if want != 0 && (w.Code != want || errorCode(t, w) != "cross_origin") {
				t.Errorf("%s with Sec-Fetch-Site %q: %d %s, want %d cross_origin", path, site, w.Code, w.Body, want)
			}
			if want == 0 && (w.Code == 403 || w.Code == 401) {
				t.Errorf("%s with Sec-Fetch-Site %q: %d", path, site, w.Code)
			}
		}
	}
}

func TestCrossOriginWriteRefused(t *testing.T) {
	e, cookie := signedInEnv(t)
	post := func(opts ...reqOpt) *httptest.ResponseRecorder {
		return e.do("POST", "/api/access", nil, append([]reqOpt{withCookie(cookie)}, opts...)...)
	}
	if w := post(); w.Code != http.StatusOK {
		t.Fatalf("a plain write: %d %s", w.Code, w.Body)
	}
	if w := post(withHeader("Origin", "https://evil.example")); w.Code != 403 || errorCode(t, w) != "cross_origin" {
		t.Errorf("Origin evil.example: %d %s", w.Code, w.Body)
	}
	if w := post(withHeader("Origin", "http://bap.test")); w.Code != http.StatusOK {
		t.Errorf("Origin of the page itself: %d %s", w.Code, w.Body)
	}
	for _, site := range []string{"cross-site", "same-site"} {
		if w := post(withHeader("Sec-Fetch-Site", site)); w.Code != 403 {
			t.Errorf("Sec-Fetch-Site %s: %d", site, w.Code)
		}
	}
	for _, kind := range []string{"text/plain", "application/x-www-form-urlencoded", "multipart/form-data", "", "application/jsonp"} {
		w := post(withHeader("Content-Type", kind), func(r *http.Request) {
			if kind == "" {
				r.Header.Del("Content-Type")
			}
		})
		if w.Code != http.StatusUnsupportedMediaType || errorCode(t, w) != "json" {
			t.Errorf("Content-Type %q: %d %s, want 415 json", kind, w.Code, w.Body)
		}
	}
	if w := post(withHeader("Content-Type", "application/json; charset=utf-8")); w.Code != http.StatusOK {
		t.Errorf("JSON with a charset: %d %s", w.Code, w.Body)
	}
	big := `{"allowedHosts":["` + strings.Repeat("a", 2<<20) + `"]}`
	if w := e.do("POST", "/api/access", &big, withCookie(cookie)); w.Code != http.StatusRequestEntityTooLarge || errorCode(t, w) != "too_large" {
		t.Errorf("2 MiB: %d %s", w.Code, w.Body)
	}
	// Without a known length, the reader stops it.
	w := e.do("POST", "/api/access", &big, withCookie(cookie), func(r *http.Request) { r.ContentLength = -1 })
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("2 MiB of unknown length: %d", w.Code)
	}
	// A refused write never reached the route: the settings are as they were.
	if hosts := e.a.AllowedHosts(); len(hosts) != 1 {
		t.Errorf("allowed hosts changed: %q", hosts)
	}
}

func TestTrustedOriginForProxy(t *testing.T) {
	e, cookie := signedInEnv(t)
	post := func() *httptest.ResponseRecorder {
		// A proxy that rewrites Host: the browser's Origin is the public name.
		return e.do("POST", "/api/access", nil, withCookie(onPort(cookie, "15580")), onHost("127.0.0.1:15580"), withHeader("Origin", "https://tunnel.example"))
	}
	if w := post(); w.Code != 403 {
		t.Fatalf("before the name is allowed: %d", w.Code)
	}
	hosts := `{"allowedHosts":["bap.test","tunnel.example"]}`
	wantStatus(t, e.do("POST", "/api/access", &hosts, withCookie(cookie)), 200)
	if w := post(); w.Code != 200 {
		t.Errorf("after: %d %s", w.Code, w.Body)
	}
	// Only the names on the list.
	w := e.do("POST", "/api/access", nil, withCookie(onPort(cookie, "15580")), onHost("127.0.0.1:15580"), withHeader("Origin", "https://evil.example"))
	if w.Code != 403 {
		t.Errorf("another origin: %d", w.Code)
	}
	// Taking the name off the list takes the trust back.
	hosts = `{"allowedHosts":["bap.test"]}`
	wantStatus(t, e.do("POST", "/api/access", &hosts, withCookie(cookie)), 200)
	if w := post(); w.Code != 403 {
		t.Errorf("after the name was removed: %d", w.Code)
	}
}

// A proxy that puts its own Host in the place of the browser's, as nginx does
// unless told otherwise, makes the setup and the login fail over plain http. The
// answer and the login page say what to change, in the same words.
func TestRewrittenHostIsExplained(t *testing.T) {
	data, err := web.Files.ReadFile("assets/labels.json")
	if err != nil {
		t.Fatal(err)
	}
	var labels struct {
		Login struct{ Errors map[string]string }
	}
	if err := json.Unmarshal(data, &labels); err != nil {
		t.Fatal(err)
	}
	e := newAuthEnv(t)
	for _, path := range []string{"/api/setup", "/api/login"} {
		w := e.do("POST", path, nil, onHost("127.0.0.1:15580"), withHeader("Origin", "http://nas.example:8080"))
		var body struct{ Error, Message string }
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusForbidden || body.Error != "cross_origin" || !strings.Contains(body.Message, "proxy_set_header Host $http_host") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
		if got := labels.Login.Errors["cross_origin"]; got != body.Message {
			t.Errorf("labels.json has %q for the login page, the answer %q", got, body.Message)
		}
	}
}

// route is one registered route and who may use it.
type route struct {
	pattern string
	rule    string // "open", "session" or "metrics"
}

// routeRules is the decision for every route in the program. A route added
// without a line here fails TestEveryRouteIsDecided, and one with no line in
// ruleFor in edge.go is closed to anyone without a session.
var routeRules = []route{
	{"GET /healthz", "open"},
	{"GET /{$}", "open"},
	{"GET /pipeline", "open"},
	{"GET /replay", "open"},
	{"GET /messages", "open"},
	{"GET /settings", "open"},
	{"GET /login", "open"},
	{"GET /assets/{path...}", "open"},
	{"GET /metrics", "metrics"},
	{"GET /api/messages", "session"},
	{"GET /api/messages/{id}", "session"},
	{"GET /api/events", "session"},
	{"GET /api/status", "session"},
	{"GET /api/schema", "session"},
	{"GET /api/tracks", "session"},
	{"GET /api/tracks/{aircraft}", "session"},
	{"GET /api/config", "session"},
	{"POST /api/draft/ops", "session"},
	{"DELETE /api/draft", "session"},
	{"POST /api/draft/check", "session"},
	{"POST /api/apply", "session"},
	{"POST /api/restore", "session"},
	{"POST /api/reload", "session"},
	{"POST /api/replay", "session"},
	{"GET /api/replay", "session"},
	{"DELETE /api/replay", "session"},
	{"GET /api/replay/rows", "session"},
	{"GET /api/session", "open"},
	{"POST /api/setup", "open"},
	{"POST /api/login", "open"},
	{"POST /api/logout", "session"},
	{"POST /api/password", "session"},
	{"GET /api/access", "session"},
	{"POST /api/access", "session"},
	{"POST /api/llm/test", "session"},
	{"GET /api/llm/signin", "session"},
	{"GET /api/llm/signin/models", "session"},
	{"POST /api/llm/signin/start", "session"},
	{"POST /api/llm/signin/finish", "session"},
	{"POST /api/llm/signout", "session"},
}

// registeredRoutes reads the patterns the program registers on its mux from
// the source of this package: the mux cannot be asked for its routes.
func registeredRoutes(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, entry := range entries {
		name := entry.Name()
		// The profiler is a server of its own, on loopback, with its own Host check.
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "profiling.go" {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	var patterns []string
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle" {
				return true
			}
			recv, _ := sel.X.(*ast.Ident)
			lit, _ := call.Args[0].(*ast.BasicLit)
			if recv == nil || recv.Name != "mux" || lit == nil || lit.Kind != token.STRING {
				t.Errorf("%s: a route is registered in a way this test cannot read: use mux.HandleFunc with a string", fset.Position(call.Pos()))
				return true
			}
			pattern, _ := strconv.Unquote(lit.Value)
			patterns = append(patterns, pattern)
			return true
		})
	}
	slices.Sort(patterns)
	return patterns
}

func requestFor(pattern string) (method, path string) {
	method, path, _ = strings.Cut(pattern, " ")
	path = strings.NewReplacer("{aircraft}", "N00001", "{id}", "m1", "{path...}", "x/y", "/{$}", "/").Replace(path)
	return method, path
}

// A route added without deciding whether it is open fails here.
func TestEveryRouteIsDecided(t *testing.T) {
	var decided []string
	for _, r := range routeRules {
		decided = append(decided, r.pattern)
	}
	slices.Sort(decided)
	found := registeredRoutes(t)
	if !slices.Equal(found, slices.Compact(slices.Clone(found))) {
		t.Errorf("a pattern is registered twice: %q", found)
	}
	for _, p := range found {
		if !slices.Contains(decided, p) {
			t.Errorf("%q is registered but not decided: add it to routeRules as open, session or metrics, and to ruleFor in edge.go if it is open", p)
		}
	}
	for _, p := range decided {
		if !slices.Contains(found, p) {
			t.Errorf("%q is in routeRules but not registered", p)
		}
	}
}

func TestDataRoutesNeedSession(t *testing.T) {
	// The job routes start a run when they are asked to.
	useProgramGlobals(t)
	e, _ := signedInEnv(t)
	useConfigFile(t, e, "")
	t.Cleanup(e.host.Settle)
	mark := knownCookie(e.login(goodPassword))
	if mark == nil {
		t.Fatal("a right login gives no mark")
	}
	addRecord(e.host, "N00001", core.StateSent) // something to leak
	// /api/events is the only stream in the table; authEnv.do cancels its
	// request, or the stream would hold the test open.
	for _, r := range routeRules {
		method, path := requestFor(r.pattern)
		anon := e.do(method, path, nil)
		signed := e.do(method, path, nil, withCookie(e.fresh()))
		if method == "GET" && r.rule != "session" {
			// HEAD is answered by a GET route, so it is decided the same way.
			head := e.do("HEAD", path, nil)
			if (head.Code == 401) != (anon.Code == 401) {
				t.Errorf("HEAD %s: %d, where GET gave %d", path, head.Code, anon.Code)
			}
		}
		switch r.rule {
		case "session":
			if !loginRefusal(t, anon) {
				t.Errorf("%s without a session: %d %s", r.pattern, anon.Code, anon.Body)
			}
			// A cookie that is not a session is not one.
			if w := e.do(method, path, nil, withCookie(&http.Cookie{Name: "bap_session", Value: "forged"})); !loginRefusal(t, w) {
				t.Errorf("%s with a forged cookie: %d", r.pattern, w.Code)
			}
			// Nor is the mark of a browser that has logged in before.
			if w := e.do(method, path, nil, withCookie(mark), withCookie(&http.Cookie{Name: "bap_session", Value: mark.Value})); !loginRefusal(t, w) {
				t.Errorf("%s with the mark of a known browser: %d", r.pattern, w.Code)
			}
			if loginRefusal(t, signed) || signed.Code == 421 || signed.Code == 403 {
				t.Errorf("%s with a session: %d %s", r.pattern, signed.Code, signed.Body)
			}
		case "open":
			if loginRefusal(t, anon) || anon.Code == 421 {
				t.Errorf("%s is open but answered %d %s", r.pattern, anon.Code, anon.Body)
			}
			// An open page or asset answers as itself: the pages 200, the root 302, an asset that is not there 404.
			if !strings.HasPrefix(path, "/api/") {
				want := http.StatusOK
				switch {
				case r.pattern == "GET /{$}":
					want = http.StatusFound
				case strings.HasPrefix(r.pattern, "GET /assets/"):
					want = http.StatusNotFound // the stand-in path "x/y" names no file
				}
				if anon.Code != want {
					t.Errorf("%s answered %d, want %d", r.pattern, anon.Code, want)
				}
			}
		case "metrics":
			if anon.Code != 401 {
				t.Errorf("%s from a stranger: %d", r.pattern, anon.Code)
			}
			if w := e.do(method, path, nil, withCookie(mark)); w.Code != 401 {
				t.Errorf("%s with the mark of a known browser: %d", r.pattern, w.Code)
			}
			if signed.Code != 200 {
				t.Errorf("%s with a session: %d", r.pattern, signed.Code)
			}
		}
		// Whatever the answer, a stranger gets no message text.
		if body := anon.Body.String(); strings.Contains(body, "MADE UP TEXT") || strings.Contains(body, "N00001") {
			t.Errorf("%s leaked to a stranger: %s", r.pattern, anon.Body)
		}
	}
	// What is not a route is closed too, apart from the pages.
	if w := e.do("GET", "/anything", nil); w.Code != 401 {
		t.Errorf("an unknown path: %d", w.Code)
	}
}

// The records of messages are the data: with a session they are
// served, without one the body is only the refusal.
func TestMessagesBodyOnlyWithSession(t *testing.T) {
	e, cookie := signedInEnv(t)
	trace := core.NewTrace()
	trace.Begin(core.TraceHead{Tail: "N00001", Text: "made up text"}, nil)
	trace.OnChange(e.host.Records().Hook(1))
	trace.EndProcess(time.Millisecond, false)
	if w := e.do("GET", "/api/messages", nil); strings.Contains(w.Body.String(), "made up") || w.Code != 401 {
		t.Errorf("without a session: %d %s", w.Code, w.Body)
	}
	if w := e.do("GET", "/api/messages", nil, withCookie(cookie)); !strings.Contains(w.Body.String(), "made up text") {
		t.Errorf("with a session: %d %s", w.Code, w.Body)
	}
	// A session that ended no longer reads.
	wantStatus(t, e.do("POST", "/api/logout", nil, withCookie(cookie)), 204)
	if w := e.do("GET", "/api/messages", nil, withCookie(cookie)); w.Code != 401 {
		t.Errorf("after logout: %d", w.Code)
	}
}

func TestMetricsTokenAndLocal(t *testing.T) {
	e, cookie := signedInEnv(t)
	get := func(opts ...reqOpt) int { return e.do("GET", "/metrics", nil, opts...).Code }
	if code := get(); code != 401 {
		t.Errorf("a stranger: %d", code)
	}
	if w := e.do("GET", "/metrics", nil); w.Header().Get("WWW-Authenticate") != "Bearer" || errorCode(t, w) != "login" {
		t.Errorf("the refusal: %v %s", w.Header(), w.Body)
	}
	if code := get(withCookie(cookie)); code != 200 {
		t.Errorf("a session: %d", code)
	}
	// Being on this machine is no login: a reverse proxy here that adds no
	// header makes every visitor look like this.
	if code := get(from(localClient)); code != 401 {
		t.Errorf("a loopback request with no session or token: %d", code)
	}
	if code := get(from(localClient), withCookie(cookie)); code != 200 {
		t.Errorf("a loopback request with a session: %d", code)
	}
	// A token.
	w := e.do("POST", "/api/access", asJSON(map[string]string{"metricsToken": "new"}), withCookie(cookie))
	wantStatus(t, w, 200)
	var made struct {
		Token        string
		MetricsToken string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &made); err != nil || made.Token == "" || made.MetricsToken != "set" {
		t.Fatalf("%v %s", err, w.Body)
	}
	if code := get(withHeader("Authorization", "Bearer "+made.Token)); code != 200 {
		t.Errorf("the token: %d", code)
	}
	if code := get(withHeader("Authorization", "bearer "+made.Token)); code != 200 {
		t.Errorf("the scheme in lower case: %d", code)
	}
	for _, bad := range []string{"Bearer wrong", "Bearer ", "Basic " + made.Token, made.Token, "Bearer " + made.Token + "x"} {
		if code := get(withHeader("Authorization", bad)); code != 401 {
			t.Errorf("Authorization %q: %d", bad, code)
		}
	}
	// The token is not kept, and is not shown again.
	if text, _ := os.ReadFile(e.dir + "/auth.json"); strings.Contains(string(text), made.Token) {
		t.Error("the token is stored in the clear")
	}
	if w := e.do("GET", "/api/access", nil, withCookie(cookie)); strings.Contains(w.Body.String(), made.Token) || !strings.Contains(w.Body.String(), `"metricsToken":"set"`) {
		t.Errorf("the view: %s", w.Body)
	}
	// It is not a login: only /metrics takes it.
	if w := e.do("GET", "/api/messages", nil, withHeader("Authorization", "Bearer "+made.Token)); w.Code != 401 {
		t.Errorf("the token on /api/messages: %d", w.Code)
	}
	// And the Host check holds for it.
	if w := e.do("GET", "/metrics", nil, withHeader("Authorization", "Bearer "+made.Token), onHost("evil.example")); w.Code != 421 {
		t.Errorf("the token on another name: %d", w.Code)
	}
	// Removed, it no longer works, and it survives a restart until then.
	again := e.reopen()
	if w := again.do("GET", "/metrics", nil, withHeader("Authorization", "Bearer "+made.Token)); w.Code != 200 {
		t.Errorf("after a restart: %d", w.Code)
	}
	wantStatus(t, e.do("POST", "/api/access", asJSON(map[string]string{"metricsToken": "remove"}), withCookie(cookie)), 200)
	if code := get(withHeader("Authorization", "Bearer "+made.Token)); code != 401 {
		t.Errorf("after removal: %d", code)
	}
}

func TestHealthzDetailOnlyLocal(t *testing.T) {
	e, cookie := signedInEnv(t)
	testutil.ResetStats(t)
	app.Sources.Store("acars", app.SourceState{Since: time.Now().Add(-5 * time.Minute)})
	text := func(w *httptest.ResponseRecorder) string { return strings.TrimSpace(w.Body.String()) }

	if w := e.do("GET", "/healthz", nil); w.Code != 503 || text(w) != "down" {
		t.Errorf("a stranger: %d %q", w.Code, text(w))
	}
	if w := e.do("GET", "/healthz", nil, withCookie(cookie)); w.Code != 503 || !strings.Contains(w.Body.String(), "acars has been disconnected") {
		t.Errorf("a session: %d %q", w.Code, text(w))
	}
	// A request from this machine has no more right to the detail than any other.
	if w := e.do("GET", "/healthz", nil, from(localClient)); w.Code != 503 || text(w) != "down" {
		t.Errorf("local without a session: %d %q", w.Code, text(w))
	}
	if w := e.do("HEAD", "/healthz", nil); w.Code != 503 {
		t.Errorf("HEAD while down: %d", w.Code)
	}
	app.Sources.Clear()
	if w := e.do("GET", "/healthz", nil); w.Code != 200 || text(w) != "ok" {
		t.Errorf("healthy: %d %q", w.Code, text(w))
	}
}

// The error lines of a config that failed are detail too.
func TestHealthzFailedRunLinesAreDetail(t *testing.T) {
	useProgramGlobals(t)
	dir := t.TempDir()
	host := newHost(t, app.HostOptions{ConfigDir: dir})
	handler := host.Handler()
	if err := host.Start(context.Background(), []byte("Stepz: []\nSteps:\n  - Filter: {Builtin: {RequireAllRegexMatches: ['(']}}\n"), t.TempDir(), "bad.yaml"); err == nil {
		t.Fatal("the bad config started")
	}
	ask := func(addr string, cookie *http.Cookie) string {
		r := httptest.NewRequest("GET", "/healthz", nil)
		r.RemoteAddr = addr
		r.Host = "127.0.0.1"
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 503 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	if got := ask("198.51.100.7:1", nil); strings.TrimSpace(got) != "not running" {
		t.Errorf("a stranger: %q", got)
	}
	if got := ask(localClient, nil); strings.TrimSpace(got) != "not running" {
		t.Errorf("local without a session: %q", got)
	}
	if got := ask("198.51.100.7:1", host.TestSession()); !strings.Contains(got, "error: ") {
		t.Errorf("a session: %q", got)
	}
}

func TestHeadersOnEveryRoute(t *testing.T) {
	// The job routes start a run when they are asked to.
	useProgramGlobals(t)
	e, cookie := signedInEnv(t)
	useConfigFile(t, e, "")
	t.Cleanup(e.host.Settle)
	const policy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; require-trusted-types-for 'script'"
	check := func(what string, w *httptest.ResponseRecorder, secure bool) {
		t.Helper()
		h := w.Header()
		for name, want := range map[string]string{
			"Content-Security-Policy":    policy,
			"X-Content-Type-Options":     "nosniff",
			"Referrer-Policy":            "no-referrer",
			"X-Frame-Options":            "DENY",
			"Cross-Origin-Opener-Policy": "same-origin",
			"Permissions-Policy":         "camera=(), microphone=(), geolocation=()",
		} {
			if h.Get(name) != want {
				t.Errorf("%s: %s is %q", what, name, h.Get(name))
			}
		}
		if got := h.Get("Strict-Transport-Security"); secure != (got == "max-age=31536000") || !secure && got != "" {
			t.Errorf("%s: HSTS %q for secure=%v", what, got, secure)
		}
		if h.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: a CORS header", what)
		}
		if strings.HasPrefix(what, "GET /api/") && h.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: Cache-Control %q", what, h.Get("Cache-Control"))
		}
	}
	tlsState := func(r *http.Request) { r.TLS = &tls.ConnectionState{} }
	for _, r := range routeRules {
		method, path := requestFor(r.pattern)
		what := r.pattern
		check(what+" with a session", e.do(method, path, nil, withCookie(e.fresh())), false)
		check(what+" without one", e.do(method, path, nil), false)
		check(what+" on a foreign name", e.do(method, path, nil, onHost("evil.example")), false)
		check(what+" cross-site", e.do(method, path, nil, withHeader("Sec-Fetch-Site", "cross-site")), false)
		check(what+" over TLS", e.do(method, path, nil, tlsState), true)
	}
	for _, path := range []string{"/", "/login", "/pipeline", "/assets/x.js", "/nothing"} {
		check("GET "+path, e.do("GET", path, nil), false)
	}
	// An answer that is a refusal for the body is one too.
	check("a wrong content type", e.do("POST", "/api/access", nil, withCookie(cookie), withHeader("Content-Type", "text/plain")), false)
	if w := e.do("GET", "/login", nil); w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("/login: Cache-Control %q", w.Header().Get("Cache-Control"))
	}
}

func TestHostPrefixCookieWhenSecure(t *testing.T) {
	e := newAuthEnv(t)
	secure := func(r *http.Request) { r.TLS = &tls.ConnectionState{} }
	cookie := e.setUp(secure)
	if cookie.Name != "__Host-bap_session" || !cookie.Secure || !cookie.HttpOnly || cookie.Path != "/" || cookie.Domain != "" || cookie.SameSite != http.SameSiteStrictMode {
		t.Errorf("secure cookie %+v", cookie)
	}
	// It opens the gate on HTTPS, and a cookie of the other name does not.
	if w := e.do("GET", "/api/access", nil, secure, withCookie(cookie)); w.Code != 200 {
		t.Errorf("the prefixed cookie over TLS: %d", w.Code)
	}
	if w := e.do("GET", "/api/access", nil, secure, withCookie(&http.Cookie{Name: "bap_session", Value: cookie.Value})); w.Code != 401 {
		t.Errorf("the plain name over TLS: %d", w.Code)
	}
	// Over plain HTTP it is the plain name, without Secure.
	login := e.login(goodPassword)
	plain := sessionCookie(t, login)
	if plain.Name != "bap_session" || plain.Secure {
		t.Errorf("plain cookie %+v", plain)
	}
	if w := e.do("GET", "/api/access", nil, withCookie(plain)); w.Code != 200 {
		t.Errorf("the plain cookie over HTTP: %d", w.Code)
	}
}

func TestForwardedProtoOnlyFromTrustedProxy(t *testing.T) {
	e, cookie := signedInEnv(t)
	proto := withHeader("X-Forwarded-Proto", "https")
	hsts := func(opts ...reqOpt) string {
		return e.do("GET", "/api/session", nil, append([]reqOpt{proto}, opts...)...).Header().Get("Strict-Transport-Security")
	}
	if got := hsts(); got != "" {
		t.Errorf("an unknown peer set HSTS: %q", got)
	}
	if got := hsts(from(localClient)); got != "" {
		t.Errorf("a loopback peer that is not trusted set HSTS: %q", got)
	}
	// A cookie made by an untrusted forwarded request is a plain one.
	login := e.login(goodPassword, proto)
	if c := sessionCookie(t, login); c.Name != "bap_session" || c.Secure {
		t.Errorf("cookie from an untrusted forwarded proto: %+v", c)
	}
	proxies := `{"trustedProxies":["127.0.0.1"]}`
	wantStatus(t, e.do("POST", "/api/access", &proxies, withCookie(cookie)), 200)
	if got := hsts(from(localClient)); got != "max-age=31536000" {
		t.Errorf("a trusted proxy's https: %q", got)
	}
	if got := hsts(from("198.51.100.7:1")); got != "" {
		t.Errorf("another peer: %q", got)
	}
	login = e.login(goodPassword, proto, from(localClient))
	if c := sessionCookie(t, login); c.Name != "__Host-bap_session" || !c.Secure {
		t.Errorf("cookie from a trusted proxy: %+v", c)
	}
	// http from the trusted proxy is not HTTPS.
	if got := e.do("GET", "/api/session", nil, from(localClient), withHeader("X-Forwarded-Proto", "http")).Header().Get("Strict-Transport-Security"); got != "" {
		t.Errorf("http from a trusted proxy: %q", got)
	}
}

func TestWritesOfASessionAreLimited(t *testing.T) {
	e, cookie := signedInEnv(t)
	other := e.login(goodPassword)
	second := sessionCookie(t, other)
	// A fixed clock puts every write in one window.
	now := time.Now()
	e.a.SetClock(func() time.Time { return now })
	allowed, limited := 0, 0
	for range 40 {
		w := e.do("POST", "/api/access", nil, withCookie(cookie))
		if w.Code == http.StatusTooManyRequests {
			limited++
			if errorCode(t, w) != "slow_down" || w.Header().Get("Retry-After") == "" {
				t.Errorf("the refusal: %s %v", w.Body, w.Header())
			}
		} else {
			allowed++
		}
	}
	if allowed != 20 || limited != 20 {
		t.Errorf("of 40 writes in one window %d were allowed and %d limited, want 20 and 20", allowed, limited)
	}
	// The next window starts afresh.
	now = now.Add(time.Second)
	if w := e.do("POST", "/api/access", nil, withCookie(cookie)); w.Code != 200 {
		t.Errorf("the next second: %d", w.Code)
	}
	// Reads are not limited, and another session has its own allowance.
	for range 30 {
		if w := e.do("GET", "/api/access", nil, withCookie(cookie)); w.Code != 200 {
			t.Fatalf("a read: %d", w.Code)
		}
	}
	if w := e.do("POST", "/api/access", nil, withCookie(second)); w.Code != 200 {
		t.Errorf("another session: %d", w.Code)
	}
}

// After every change of the access settings the trusted proxies in memory are
// the ones just saved, and at the end the file holds what memory holds. The
// hook runs inside the change, under the lock, so this checks that memory is set
// in the same critical section as the file: a change that set it after
// releasing the lock would let another change slip between, leaving the two
// different. It needs no timing.
func TestAccessChangesAtOnceAgree(t *testing.T) {
	e, cookie := signedInEnv(t)
	var mu sync.Mutex
	var seen int
	e.a.AfterSave(func(saved, trusted []string) {
		mu.Lock()
		defer mu.Unlock()
		seen++
		if !slices.Equal(saved, trusted) {
			t.Errorf("saved trusted proxies %v, but memory holds %v", saved, trusted)
		}
	})
	t.Cleanup(func() { e.a.AfterSave(nil) })

	post := func(p string) {
		b, _ := json.Marshal(map[string]any{"trustedProxies": []string{p}})
		body := string(b)
		e.do("POST", "/api/access", &body, withCookie(cookie))
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			post(fmt.Sprintf("198.51.100.%d", i+1))
		}()
	}
	wg.Wait()
	if err := e.a.SetTrustedProxies([]string{"198.51.100.99"}); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if seen == 0 {
		t.Fatal("no change reached the hook")
	}
	stored := e.reopen().a.TrustedProxies() // what the file holds
	if !slices.Equal(stored, e.a.TrustedProxies()) {
		t.Errorf("the file holds %v, memory %v", stored, e.a.TrustedProxies())
	}
}
