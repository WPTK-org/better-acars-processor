package app_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
)

const (
	goodPassword = "correct horse battery"
	otherClient  = "198.51.100.7:5555"
)

// authEnv is a Host's login routes over a folder of their own, answered
// without a network.
type authEnv struct {
	t    *testing.T
	dir  string
	host *app.Host
	h    http.Handler
	a    *app.Auth
}

func openAuthEnv(t *testing.T, dir string) *authEnv {
	t.Helper()
	host := app.NewHost(app.HostOptions{ConfigDir: dir})
	e := &authEnv{t: t, dir: dir, host: host, h: host.Handler(), a: host.Auth()}
	e.a.SetIterations(1000)
	e.a.SetMinFailure(0)
	return e
}

func newAuthEnv(t *testing.T) *authEnv {
	t.Helper()
	return openAuthEnv(t, t.TempDir())
}

// reopen starts the program again over the same folder.
func (e *authEnv) reopen() *authEnv { return openAuthEnv(e.t, e.dir) }

type reqOpt func(*http.Request)

func from(addr string) reqOpt          { return func(r *http.Request) { r.RemoteAddr = addr } }
func onHost(host string) reqOpt        { return func(r *http.Request) { r.Host = host } }
func withCookie(c *http.Cookie) reqOpt { return func(r *http.Request) { r.AddCookie(c) } }
func withHeader(k, v string) reqOpt    { return func(r *http.Request) { r.Header.Set(k, v) } }

func asJSON(v map[string]string) *string {
	b, _ := json.Marshal(v)
	s := string(b)
	return &s
}

func (e *authEnv) do(method, path string, body *string, opts ...reqOpt) *httptest.ResponseRecorder {
	e.t.Helper()
	text := "{}"
	if body != nil {
		text = *body
	}
	r := httptest.NewRequest(method, "http://bap.test"+path, strings.NewReader(text))
	r.RemoteAddr = otherClient
	if path == "/api/events" {
		// A stream that has nothing to wait for: the client is gone once it has been told.
		ctx, cancel := context.WithCancel(r.Context())
		cancel()
		r = r.WithContext(ctx)
	}
	r.Header.Set("Content-Type", "application/json")
	for _, o := range opts {
		o(r)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

func (e *authEnv) code() string {
	e.t.Helper()
	data, err := os.ReadFile(filepath.Join(e.dir, "setup-code.txt"))
	if err != nil {
		e.t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

func (e *authEnv) state(opts ...reqOpt) string {
	e.t.Helper()
	w := e.do("GET", "/api/session", nil, opts...)
	var body struct{ State string }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		e.t.Fatalf("session answer %q: %v", w.Body.String(), err)
	}
	return body.State
}

// isSessionCookieName accepts the cookie base name, with or without the __Host- prefix, and with or without
// an underscore and a port.
func isSessionCookieName(name string) bool { return sessionCookieName.MatchString(name) }

var sessionCookieName = regexp.MustCompile(`^(__Host-)?bap_session(_[0-9]+)?$`)

func sessionCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if isSessionCookieName(c.Name) && c.MaxAge >= 0 {
			return c
		}
	}
	t.Fatalf("no session cookie in %v (status %d)", w.Result().Header, w.Code)
	return nil
}

func wantStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status %d, want %d: %s", w.Code, want, w.Body.String())
	}
}

// setUp sets the password and returns the cookie of the session that does it.
func (e *authEnv) setUp(opts ...reqOpt) *http.Cookie {
	e.t.Helper()
	w := e.do("POST", "/api/setup", asJSON(map[string]string{"code": e.code(), "password": goodPassword}), opts...)
	wantStatus(e.t, w, http.StatusNoContent)
	return sessionCookie(e.t, w)
}

func (e *authEnv) login(password string, opts ...reqOpt) *httptest.ResponseRecorder {
	return e.do("POST", "/api/login", asJSON(map[string]string{"password": password}), opts...)
}

func TestAuthFileFailsClosed(t *testing.T) {
	good := `{"version":1,"pbkdf2":{"hash":"sha256","iterations":1000,"salt":"AAAAAAAAAAAAAAAAAAAAAA==","key":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="},"allowedHosts":[],"trustedProxies":[],"metricsToken":null}`
	// The name is not on a list the damaged file cannot give, so ask by address.
	here := onHost("127.0.0.1")
	file := func(contents string) func(dir string) error {
		return func(dir string) error { return os.WriteFile(filepath.Join(dir, "auth.json"), []byte(contents), 0o600) }
	}
	cases := map[string]func(dir string) error{
		"truncated": file(good[:60]),
		"empty":     file(""),
		"unreadable": func(dir string) error { // a folder cannot be read as a file
			return os.Mkdir(filepath.Join(dir, "auth.json"), 0o700)
		},
		"wrong version": file(strings.Replace(good, `"version":1`, `"version":9`, 1)),
		"short key":     file(strings.Replace(good, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "AAAA", 1)),
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := damage(dir); err != nil {
				t.Fatal(err)
			}
			e := openAuthEnv(t, dir)
			if got := e.state(here); got != "setup_blocked" {
				t.Fatalf("state %q, want setup_blocked", got)
			}
			w := e.do("POST", "/api/setup", asJSON(map[string]string{"code": "AAAA-AAAA-AAAA-AAAA", "password": goodPassword}), here)
			wantStatus(t, w, http.StatusConflict)
			if !strings.Contains(w.Body.String(), "setup_blocked") {
				t.Errorf("setup answer %s", w.Body.String())
			}
			wantStatus(t, e.login(goodPassword, here), http.StatusConflict)
			if _, err := os.Stat(filepath.Join(dir, "setup-code.txt")); err == nil {
				t.Error("a setup code was made for a blocked file")
			}
		})
	}
	t.Run("missing is not blocked", func(t *testing.T) {
		if got := newAuthEnv(t).state(); got != "setup" {
			t.Errorf("state %q, want setup", got)
		}
	})
	t.Run("a good file is accepted", func(t *testing.T) {
		dir := t.TempDir()
		if err := file(good)(dir); err != nil {
			t.Fatal(err)
		}
		if got := openAuthEnv(t, dir).state(here); got != "login" {
			t.Errorf("state %q, want login", got)
		}
	})
}

func TestSetupCodeFile(t *testing.T) {
	e := newAuthEnv(t)
	first := e.code()
	if len(strings.ReplaceAll(first, "-", "")) != 16 { // 80 bits in base 32
		t.Errorf("code %q is not 80 bits", first)
	}
	wrong := func() *httptest.ResponseRecorder {
		return e.do("POST", "/api/setup", asJSON(map[string]string{"code": "AAAA-AAAA-AAAA-AAAA", "password": goodPassword}))
	}
	for i := 1; i <= 4; i++ {
		wantStatus(t, wrong(), http.StatusForbidden)
		if got := e.code(); got != first {
			t.Fatalf("the code changed after %d wrong ones", i)
		}
	}
	wantStatus(t, wrong(), http.StatusForbidden)
	if got := e.code(); got != first {
		t.Fatal("the code changed after 5 wrong ones")
	}

	cookie := e.setUp(from("198.51.100.98:1"))
	if _, err := os.Stat(filepath.Join(e.dir, "setup-code.txt")); !os.IsNotExist(err) {
		t.Errorf("setup-code.txt is still there: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(e.dir, "auth.json"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("auth.json has mode %v", info.Mode().Perm())
		}
	}
	// Setup is over.
	w := e.do("POST", "/api/setup", asJSON(map[string]string{"code": first, "password": goodPassword}), from("198.51.100.97:1"))
	wantStatus(t, w, http.StatusConflict)
	if !strings.Contains(w.Body.String(), "already_set") {
		t.Errorf("answer %s", w.Body.String())
	}
	if got := e.state(withCookie(cookie)); got != "in" {
		t.Errorf("state %q, want in", got)
	}
	if got := e.state(); got != "login" {
		t.Errorf("state without the cookie %q, want login", got)
	}
}

func TestSetupCodeIsAcceptedInAnyCaseAndSpacing(t *testing.T) {
	e := newAuthEnv(t)
	code := strings.ToLower(strings.ReplaceAll(e.code(), "-", " "))
	w := e.do("POST", "/api/setup", asJSON(map[string]string{"code": code, "password": goodPassword}))
	wantStatus(t, w, http.StatusNoContent)
}

func TestSetupCodeIsNewAtEveryStart(t *testing.T) {
	e := newAuthEnv(t)
	first := e.code()
	if second := e.reopen().code(); second == first {
		t.Error("a restart kept the code")
	}
}

func TestSetupLearnsHost(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp(onHost("Tunnel.Example.com:8443"))
	got := e.a.AllowedHosts()
	if len(got) != 1 || got[0] != "tunnel.example.com" {
		t.Errorf("allowed hosts %v", got)
	}
	var f struct{ AllowedHosts []string }
	data, err := os.ReadFile(filepath.Join(e.dir, "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &f); err != nil || len(f.AllowedHosts) != 1 || f.AllowedHosts[0] != "tunnel.example.com" {
		t.Errorf("auth.json has %s, %v", data, err)
	}
}

func TestSetupChecksPassword(t *testing.T) {
	e := newAuthEnv(t)
	post := func(password string) *httptest.ResponseRecorder {
		return e.do("POST", "/api/setup", asJSON(map[string]string{"code": e.code(), "password": password}))
	}
	w := post(strings.Repeat("a", 11))
	wantStatus(t, w, http.StatusBadRequest)
	if !strings.Contains(w.Body.String(), `"password_short"`) || !strings.Contains(w.Body.String(), `"min":12`) {
		t.Errorf("short: %s", w.Body.String())
	}
	w = post(strings.Repeat("a", 257))
	wantStatus(t, w, http.StatusBadRequest)
	if !strings.Contains(w.Body.String(), `"password_long"`) || !strings.Contains(w.Body.String(), `"max":256`) {
		t.Errorf("long: %s", w.Body.String())
	}
	// Bytes, not characters: 129 two-byte characters are 258 bytes.
	wantStatus(t, post(strings.Repeat("é", 129)), http.StatusBadRequest)
	// None of those used up the code or ended setup, and the edge is fine.
	wantStatus(t, post(strings.Repeat("a", 256)), http.StatusNoContent)
}

func TestBodyCap(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	wantStatus(t, e.do("POST", "/api/login", asJSON(map[string]string{"password": strings.Repeat("a", 1100)})), http.StatusRequestEntityTooLarge)
	// Padding after a small value counts too.
	padded := `{"password":"x"}` + strings.Repeat(" ", 2000)
	wantStatus(t, e.do("POST", "/api/login", &padded), http.StatusRequestEntityTooLarge)
	for _, body := range []string{`{"password":"x","extra":1}`, `x`, `{} {}`} {
		wantStatus(t, e.do("POST", "/api/login", &body), http.StatusBadRequest)
	}
}

func TestLoginRateLimitAtomic(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	before := e.a.Hashes()
	const parallel = 20
	answers := make(chan *httptest.ResponseRecorder, parallel)
	var wg sync.WaitGroup
	for range parallel {
		wg.Go(func() { answers <- e.login("not the password at all") })
	}
	wg.Wait()
	close(answers)
	counts := map[int]int{}
	for w := range answers {
		counts[w.Code]++
		if w.Code == http.StatusTooManyRequests && w.Header().Get("Retry-After") == "" {
			t.Error("a 429 without Retry-After")
		}
	}
	if counts[http.StatusUnauthorized] != 5 || counts[http.StatusTooManyRequests] != parallel-5 {
		t.Errorf("answers %v, want 5 wrong and %d slow down", counts, parallel-5)
	}
	if hashes := e.a.Hashes() - before; hashes > 5 {
		t.Errorf("%d passwords were hashed, at most 5 are allowed", hashes)
	}
	// The owner, even from this address, is let in once the wait is over.
	later := time.Now().Add(31 * time.Second)
	e.a.SetClock(func() time.Time { return later })
	wantStatus(t, e.login(goodPassword), http.StatusNoContent)
}

func TestIPv6Slash64(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	for range 5 {
		wantStatus(t, e.login("wrong password!", from("[2001:db8:1:2::1]:4000")), http.StatusUnauthorized)
	}
	// The sixth, from another address of the same /64, shares the bucket.
	w := e.login("wrong password!", from("[2001:db8:1:2:ffff:0:0:9]:4000"))
	wantStatus(t, w, http.StatusTooManyRequests)
	if w.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	var body struct {
		Error      string
		RetryAfter int
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error != "slow_down" || body.RetryAfter < 1 {
		t.Errorf("body %s, %v", w.Body.String(), err)
	}
	// Another /64, and an IPv4 address, have tries of their own.
	wantStatus(t, e.login("wrong password!", from("[2001:db8:1:3::1]:4000")), http.StatusUnauthorized)
	wantStatus(t, e.login("wrong password!", from("192.0.2.1:4000")), http.StatusUnauthorized)
}

func TestSixthWrongPasswordFromOneAddress(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	for range 5 {
		wantStatus(t, e.login("wrong password!"), http.StatusUnauthorized)
	}
	w := e.login("wrong password!")
	wantStatus(t, w, http.StatusTooManyRequests)
	if got := w.Header().Get("Retry-After"); got != "30" {
		t.Errorf("Retry-After %q, want 30", got)
	}
	// Even the right password waits its turn.
	wantStatus(t, e.login(goodPassword), http.StatusTooManyRequests)
}

func TestFailuresAnswerAlikeAndNotSooner(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	e.a.SetMinFailure(250 * time.Millisecond)
	start := time.Now()
	short := e.login("x")
	long := e.login(strings.Repeat("y", 300), from("192.0.2.2:1"))
	wrong := e.login("a wrong one, 16 chars", from("192.0.2.3:1"))
	if elapsed := time.Since(start); elapsed < 3*250*time.Millisecond {
		t.Errorf("three failures took %v", elapsed)
	}
	for _, w := range []*httptest.ResponseRecorder{short, long, wrong} {
		wantStatus(t, w, http.StatusUnauthorized)
		if w.Body.String() != wrong.Body.String() {
			t.Errorf("different failure bodies: %q and %q", w.Body.String(), wrong.Body.String())
		}
	}
}

func TestSessionPolicy(t *testing.T) {
	e := newAuthEnv(t)
	now := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	e.a.SetClock(func() time.Time { return now })
	e.setUp()

	t.Run("idle", func(t *testing.T) {
		c := sessionCookie(t, e.login(goodPassword))
		now = now.Add(11*time.Hour + 59*time.Minute)
		if e.state(withCookie(c)) != "in" {
			t.Fatal("ended before 12 hours")
		}
		// Use counts: another 11 hours 59 minutes is still fine.
		now = now.Add(11*time.Hour + 59*time.Minute)
		if e.state(withCookie(c)) != "in" {
			t.Fatal("use did not keep the session")
		}
		now = now.Add(12 * time.Hour)
		if got := e.state(withCookie(c)); got != "login" {
			t.Errorf("an idle session: state %q", got)
		}
	})
	t.Run("absolute", func(t *testing.T) {
		c := sessionCookie(t, e.login(goodPassword))
		for range 6 * 24 { // used every hour for six days
			now = now.Add(time.Hour)
			if e.state(withCookie(c)) != "in" {
				t.Fatal("ended early")
			}
		}
		for range 23 { // 167 hours old, still in use
			now = now.Add(time.Hour)
			if e.state(withCookie(c)) != "in" {
				t.Fatal("ended before 7 days")
			}
		}
		now = now.Add(2 * time.Hour)
		if got := e.state(withCookie(c)); got != "login" {
			t.Errorf("a session past 7 days: state %q", got)
		}
	})
	t.Run("evict oldest", func(t *testing.T) {
		var cookies []*http.Cookie
		for range 21 {
			now = now.Add(time.Minute)
			cookies = append(cookies, sessionCookie(t, e.login(goodPassword)))
		}
		if got := e.state(withCookie(cookies[0])); got != "login" {
			t.Errorf("the oldest of 21 sessions: state %q", got)
		}
		for i, c := range cookies[1:] {
			if got := e.state(withCookie(c)); got != "in" {
				t.Errorf("session %d: state %q", i+1, got)
			}
		}
	})
}

func TestLogoutDeletesServerSide(t *testing.T) {
	e := newAuthEnv(t)
	first := e.setUp()
	second := sessionCookie(t, e.login(goodPassword))
	if first.Value == second.Value {
		t.Fatal("login reused a token")
	}
	third := sessionCookie(t, e.login(goodPassword))
	if third.Value == second.Value {
		t.Fatal("a second login reused the token")
	}

	// Without a session there is nothing to end.
	wantStatus(t, e.do("POST", "/api/logout", nil), http.StatusUnauthorized)

	w := e.do("POST", "/api/logout", nil, withCookie(second))
	wantStatus(t, w, http.StatusNoContent)
	cleared := false
	for _, c := range w.Result().Cookies() {
		cleared = cleared || c.Name == "bap_session" && c.MaxAge < 0
	}
	if !cleared {
		t.Error("the cookie was not cleared")
	}
	// The browser may keep sending the old cookie: the server has forgotten it.
	if got := e.state(withCookie(second)); got != "login" {
		t.Errorf("state after logout %q", got)
	}
	wantStatus(t, e.do("POST", "/api/logout", nil, withCookie(second)), http.StatusUnauthorized)
	wantStatus(t, e.do("POST", "/api/password", asJSON(map[string]string{"current": goodPassword, "new": "another long password"}), withCookie(second)), http.StatusUnauthorized)
	// The others are untouched.
	if e.state(withCookie(first)) != "in" || e.state(withCookie(third)) != "in" {
		t.Error("logout ended another session")
	}
}

func TestPasswordChangeEndsOtherSessions(t *testing.T) {
	e := newAuthEnv(t)
	a := e.setUp()
	b := sessionCookie(t, e.login(goodPassword))
	change := func(current, next string, c *http.Cookie) *httptest.ResponseRecorder {
		return e.do("POST", "/api/password", asJSON(map[string]string{"current": current, "new": next}), withCookie(c))
	}
	wantStatus(t, change("not it, but long", "another long password", a), http.StatusUnauthorized)
	wantStatus(t, change(goodPassword, "short", a), http.StatusBadRequest)
	wantStatus(t, change(goodPassword, strings.Repeat("z", 257), a), http.StatusBadRequest)
	if e.state(withCookie(a)) != "in" || e.state(withCookie(b)) != "in" {
		t.Fatal("a refused change ended a session")
	}
	// Without a session, the current password alone is not enough.
	wantStatus(t, e.do("POST", "/api/password", asJSON(map[string]string{"current": goodPassword, "new": "another long password"})), http.StatusUnauthorized)

	w := change(goodPassword, "another long password", a)
	wantStatus(t, w, http.StatusNoContent)
	fresh := sessionCookie(t, w)
	if fresh.Value == a.Value {
		t.Error("the session token was kept")
	}
	if e.state(withCookie(a)) != "login" || e.state(withCookie(b)) != "login" {
		t.Error("an old session survived the change")
	}
	if e.state(withCookie(fresh)) != "in" {
		t.Error("the new session is not valid")
	}
	wantStatus(t, e.login(goodPassword, from("192.0.2.10:1")), http.StatusUnauthorized)
	wantStatus(t, e.login("another long password"), http.StatusNoContent)
	// It is stored: a restart keeps it.
	wantStatus(t, e.reopen().login("another long password"), http.StatusNoContent)
}

func TestRehashOnLogin(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp() // stored with 1000 iterations
	iterations := func() int {
		data, err := os.ReadFile(filepath.Join(e.dir, "auth.json"))
		if err != nil {
			t.Fatal(err)
		}
		var f struct{ PBKDF2 struct{ Iterations int } }
		if err := json.Unmarshal(data, &f); err != nil {
			t.Fatal(err)
		}
		return f.PBKDF2.Iterations
	}
	if got := iterations(); got != 1000 {
		t.Fatalf("stored with %d iterations", got)
	}
	e.a.SetIterations(2000) // the program now asks for more
	wantStatus(t, e.login("wrong password here"), http.StatusUnauthorized)
	if got := iterations(); got != 1000 {
		t.Errorf("a wrong password changed the stored hash to %d iterations", got)
	}
	wantStatus(t, e.login(goodPassword, from("192.0.2.5:1")), http.StatusNoContent)
	if got := iterations(); got != 2000 {
		t.Fatalf("stored with %d iterations after login, want 2000", got)
	}
	wantStatus(t, e.login(goodPassword, from("192.0.2.6:1")), http.StatusNoContent)
	wantStatus(t, e.reopen().login(goodPassword), http.StatusNoContent)
}

func TestResetPasswordFlag(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp(onHost("tunnel.example.com"))
	var out strings.Builder
	if code := app.ResetPassword(&out, e.dir); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	data, err := os.ReadFile(filepath.Join(e.dir, "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		PBKDF2       *json.RawMessage
		AllowedHosts []string
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	if f.PBKDF2 != nil && string(*f.PBKDF2) != "null" {
		t.Errorf("the hash is still there: %s", data)
	}
	if len(f.AllowedHosts) != 1 || f.AllowedHosts[0] != "tunnel.example.com" {
		t.Errorf("allowed hosts %v", f.AllowedHosts)
	}
	n := e.reopen()
	if n.state() != "setup" {
		t.Errorf("state %q after reset, want setup", n.state())
	}
	_ = n.code()

	t.Run("no file", func(t *testing.T) {
		if code := app.ResetPassword(&out, t.TempDir()); code != 0 {
			t.Errorf("exit %d", code)
		}
	})
	t.Run("a file that cannot be read is left alone", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "auth.json")
		if err := os.WriteFile(path, []byte(`{"version":1,`), 0o600); err != nil {
			t.Fatal(err)
		}
		if code := app.ResetPassword(&out, dir); code != 1 {
			t.Errorf("exit %d, want 1", code)
		}
		if got, _ := os.ReadFile(path); string(got) != `{"version":1,` {
			t.Errorf("the file was changed to %q", got)
		}
	})
}

func TestCookieAttributesAndProxies(t *testing.T) {
	e := newAuthEnv(t)
	plain := e.do("POST", "/api/setup", asJSON(map[string]string{"code": e.code(), "password": goodPassword}))
	wantStatus(t, plain, http.StatusNoContent)
	c := sessionCookie(t, plain)
	if c.Name != "bap_session" || !c.HttpOnly || c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" {
		t.Errorf("plain cookie %+v", c)
	}
	// A forwarded proto means nothing from a stranger.
	w := e.login(goodPassword, withHeader("X-Forwarded-Proto", "https"))
	if c := sessionCookie(t, w); c.Name != "bap_session" || c.Secure {
		t.Errorf("an untrusted proxy made the cookie %+v", c)
	}
	if err := e.a.SetTrustedProxies([]string{"192.0.2.0/24", "2001:db8::1"}); err != nil {
		t.Fatal(err)
	}
	via := []reqOpt{from("192.0.2.9:1"), withHeader("X-Forwarded-Proto", "https")}
	secure := sessionCookie(t, e.login(goodPassword, via...))
	if secure.Name != "__Host-bap_session" || !secure.Secure || !secure.HttpOnly || secure.SameSite != http.SameSiteStrictMode || secure.Path != "/" || secure.Domain != "" {
		t.Errorf("secure cookie %+v", secure)
	}
	// That cookie is read back on a secure request, and only there.
	if e.state(append(via, withCookie(secure))...) != "in" {
		t.Error("the secure cookie was not accepted")
	}
	if e.state(append(via, withCookie(&http.Cookie{Name: "bap_session", Value: secure.Value}))...) != "login" {
		t.Error("a plain cookie was accepted on a secure request")
	}
}

func TestForwardedAddressNeedsATrustedProxy(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	// From a stranger the header is ignored: the sixth guess is limited
	// however many names the stranger gives.
	for i := range 5 {
		wantStatus(t, e.login("wrong password!", withHeader("X-Forwarded-For", "203.0.113."+string(rune('1'+i))+", 10.0.0.1")), http.StatusUnauthorized)
	}
	wantStatus(t, e.login("wrong password!", withHeader("X-Forwarded-For", "203.0.113.9")), http.StatusTooManyRequests)

	// Through a trusted proxy each client has its own tries, and a name the
	// client made up in front of the real one does not matter.
	if err := e.a.SetTrustedProxies([]string{"127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	proxy := from("127.0.0.1:5000")
	for i := range 5 {
		wantStatus(t, e.login("wrong password!", proxy, withHeader("X-Forwarded-For", "9.9.9."+string(rune('0'+i))+", 203.0.113.50")), http.StatusUnauthorized)
	}
	wantStatus(t, e.login("wrong password!", proxy, withHeader("X-Forwarded-For", "1.1.1.1, 203.0.113.50")), http.StatusTooManyRequests)
}

func TestAccessSettersValidate(t *testing.T) {
	e := newAuthEnv(t)
	if err := e.a.SetAllowedHosts([]string{"Bap.Example.com:8080", "bap.example.com", "192.0.2.1"}); err != nil {
		t.Fatal(err)
	}
	if got := e.a.AllowedHosts(); len(got) != 2 || got[0] != "bap.example.com" || got[1] != "192.0.2.1" {
		t.Errorf("allowed hosts %v", got)
	}
	for _, bad := range []string{"", "a b", "a/b", "a@b", "x?y"} {
		if err := e.a.SetAllowedHosts([]string{bad}); err == nil {
			t.Errorf("%q was accepted as a host", bad)
		}
	}
	if err := e.a.SetTrustedProxies([]string{"not an address"}); err == nil {
		t.Error("a bad proxy was accepted")
	}
	if got := e.a.AllowedHosts(); len(got) != 2 {
		t.Errorf("a refused change altered the hosts: %v", got)
	}
	if e.a.CheckMetricsToken("anything") {
		t.Error("a token matched with none set")
	}
	sum := sha256.Sum256([]byte("metrics-token-1"))
	if err := e.a.SetMetricsTokenHash(sum[:]); err != nil {
		t.Fatal(err)
	}
	if !e.a.CheckMetricsToken("metrics-token-1") || e.a.CheckMetricsToken("metrics-token-2") {
		t.Error("the metrics token check is wrong")
	}
	// It survives a restart, and removing it works.
	if got := e.reopen().a.MetricsTokenHash(); string(got) != string(sum[:]) {
		t.Error("the metrics token was not stored")
	}
	if err := e.a.SetMetricsTokenHash(nil); err != nil || e.a.MetricsTokenHash() != nil {
		t.Errorf("remove: %v", err)
	}
}

func TestOwnerAtTheMachineGetsInDuringAnAttack(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	for i := range 40 { // one failure each from many addresses
		e.login("wrong password!", from(fmt.Sprintf("203.0.113.%d:1", i+1)))
	}
	wantStatus(t, e.login("wrong password!", from("198.51.100.200:1")), http.StatusTooManyRequests)
	wantStatus(t, e.login(goodPassword, from("127.0.0.1:4000")), http.StatusNoContent)
	// A request relayed for someone else is not local, even from loopback.
	wantStatus(t, e.login(goodPassword, from("127.0.0.1:4000"), withHeader("X-Forwarded-For", "203.0.113.99")), http.StatusTooManyRequests)
	// Any header a proxy adds says so, not only the common ones.
	for name, value := range map[string]string{"X-Real-IP": "203.0.113.99", "Via": "1.1 proxy", "True-Client-IP": "203.0.113.99", "CF-Ray": "abc", "X-Forwarded-Host": "example.org"} {
		wantStatus(t, e.login(goodPassword, from("127.0.0.1:4000"), withHeader(name, value)), http.StatusTooManyRequests)
	}
}

// A local request is held to its own bucket: app.ClientFreeTries wrong passwords,
// then one try per app.ClientRetryAfter. A proxy on this machine that adds no
// header makes every visitor local, so this is the bound they share.
func TestLocalWrongPasswordsAreLimitedByTheirOwnBucket(t *testing.T) {
	e := newAuthEnv(t)
	now := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	e.a.SetClock(func() time.Time { return now })
	e.setUp()
	local := from("127.0.0.1:4000")
	for range app.ClientFreeTries {
		wantStatus(t, e.login("wrong password!", local), http.StatusUnauthorized)
	}
	wantStatus(t, e.login("wrong password!", local), http.StatusTooManyRequests)
	wantStatus(t, e.login(goodPassword, local), http.StatusTooManyRequests) // even the right one waits
	now = now.Add(app.ClientRetryAfter - time.Second)
	wantStatus(t, e.login("wrong password!", local), http.StatusTooManyRequests)
	now = now.Add(time.Second)
	wantStatus(t, e.login("wrong password!", local), http.StatusUnauthorized) // one try
	wantStatus(t, e.login("wrong password!", local), http.StatusTooManyRequests)
	now = now.Add(app.ClientRetryAfter)
	wantStatus(t, e.login("wrong password!", local), http.StatusUnauthorized)
	wantStatus(t, e.login("wrong password!", local), http.StatusTooManyRequests)
	// The bucket is its own: a remote client is not held by it.
	wantStatus(t, e.login("wrong password!", from("203.0.113.7:1")), http.StatusUnauthorized)
}

// Wrong setup codes from a local request are never a lockout, but the bucket's
// limit holds: app.ClientFreeTries, then one try per app.ClientRetryAfter.
func TestLocalWrongSetupCodesAreLimitedByTheirOwnBucket(t *testing.T) {
	e := newAuthEnv(t)
	now := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	e.a.SetClock(func() time.Time { return now })
	code := e.code()
	local := from("127.0.0.1:4000")
	wrong := asJSON(map[string]string{"code": "AAAA-AAAA-AAAA-AAAA", "password": goodPassword})
	for range app.ClientFreeTries {
		wantStatus(t, e.do("POST", "/api/setup", wrong, local), http.StatusForbidden)
	}
	wantStatus(t, e.do("POST", "/api/setup", wrong, local), http.StatusTooManyRequests)
	wantStatus(t, e.do("POST", "/api/setup", asJSON(map[string]string{"code": code, "password": goodPassword}), local), http.StatusTooManyRequests)
	now = now.Add(app.ClientRetryAfter)
	wantStatus(t, e.do("POST", "/api/setup", wrong, local), http.StatusForbidden) // one try
	wantStatus(t, e.do("POST", "/api/setup", wrong, local), http.StatusTooManyRequests)
	// No lockout of hours: after one wait the right code gets in.
	now = now.Add(app.ClientRetryAfter)
	wantStatus(t, e.do("POST", "/api/setup", asJSON(map[string]string{"code": code, "password": goodPassword}), local), http.StatusNoContent)
}

func TestWrongCodesFromOneClientDoNotReplaceTheCodeForOthers(t *testing.T) {
	e := newAuthEnv(t)
	first := e.code()
	// Four wrong codes from each of three clients: nobody has made five.
	for _, addr := range []string{"203.0.113.1:1", "203.0.113.2:1", "203.0.113.3:1"} {
		for range 4 {
			wantStatus(t, e.do("POST", "/api/setup", asJSON(map[string]string{"code": "AAAA-AAAA-AAAA-AAAA", "password": goodPassword}), from(addr)), http.StatusForbidden)
		}
	}
	if got := e.code(); got != first {
		t.Fatal("wrong codes from different clients replaced the code")
	}
	e.setUp(from("127.0.0.1:1"))
}

func TestOldSessionsDoNotPushOutLiveOnes(t *testing.T) {
	e := newAuthEnv(t)
	now := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	e.a.SetClock(func() time.Time { return now })
	e.setUp()
	// The live session is the oldest by creation, so only the dead ones going
	// first keeps it.
	now = now.Add(time.Minute) // setUp's own session is older
	live := sessionCookie(t, e.login(goodPassword))
	var old []*http.Cookie
	for range 19 {
		now = now.Add(time.Minute)
		old = append(old, sessionCookie(t, e.login(goodPassword)))
	}
	for range 5 { // 15 hours: the 19 are idle, the live one is used every 3
		now = now.Add(3 * time.Hour)
		if got := e.state(withCookie(live)); got != "in" {
			t.Fatalf("the live session at %v: state %q", now, got)
		}
	}
	sessionCookie(t, e.login(goodPassword)) // the 21st: 20 are held, 19 of them dead
	if got := e.state(withCookie(live)); got != "in" {
		t.Errorf("a live session next to expired ones: state %q", got)
	}
	if got := e.state(withCookie(old[0])); got != "login" {
		t.Errorf("an idle session: state %q", got)
	}
}

func TestForwardedHeadersAreReadFromTheNearestProxy(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	if err := e.a.SetTrustedProxies([]string{"127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	proxy := from("127.0.0.1:5000")
	// A proxy that is not Cloudflare passes the client's own CF-Connecting-IP
	// on: the client does not get a bucket per guess.
	for i := range 5 {
		wantStatus(t, e.login("wrong password!", proxy, withHeader("X-Forwarded-For", "203.0.113.50"), withHeader("CF-Connecting-IP", fmt.Sprintf("9.9.9.%d", i))), http.StatusUnauthorized)
	}
	wantStatus(t, e.login("wrong password!", proxy, withHeader("X-Forwarded-For", "203.0.113.50"), withHeader("CF-Connecting-IP", "9.9.9.99")), http.StatusTooManyRequests)

	// An appending proxy: the first X-Forwarded-Proto is the client's.
	plain := sessionCookie(t, e.login(goodPassword, proxy, withHeader("X-Forwarded-For", "203.0.113.60"), withHeader("X-Forwarded-Proto", "https, http")))
	if plain.Secure {
		t.Errorf("a client's https made the cookie %+v", plain)
	}
	secure := sessionCookie(t, e.login(goodPassword, proxy, withHeader("X-Forwarded-For", "203.0.113.61"), withHeader("X-Forwarded-Proto", "http, https")))
	if !secure.Secure {
		t.Errorf("the proxy's https did not make the cookie %+v", secure)
	}
}

// Five wrong codes from one client shut that client out for hours, and leave the
// code as it was, so the owner's copy of it still works.
func TestWrongCodesLockOutTheClientAndKeepTheCode(t *testing.T) {
	e := newAuthEnv(t)
	now := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	e.a.SetClock(func() time.Time { return now })
	first := e.code()
	attacker := from("203.0.113.1:1")
	for range 5 {
		wantStatus(t, e.do("POST", "/api/setup", asJSON(map[string]string{"code": "AAAA-AAAA-AAAA-AAAA", "password": goodPassword}), attacker), http.StatusForbidden)
	}
	w := e.do("POST", "/api/setup", asJSON(map[string]string{"code": first, "password": goodPassword}), attacker)
	wantStatus(t, w, http.StatusTooManyRequests)
	var body struct {
		Error      string
		RetryAfter int
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error != "slow_down" || body.RetryAfter < 3600 {
		t.Errorf("answer %s, want slow_down with a wait of hours", w.Body.String())
	}
	// Past the limiter's own wait the client is still shut out.
	now = now.Add(time.Hour)
	wantStatus(t, e.do("POST", "/api/setup", asJSON(map[string]string{"code": first, "password": goodPassword}), attacker), http.StatusTooManyRequests)
	if got := e.code(); got != first {
		t.Fatalf("the code changed from %q to %q", first, got)
	}
	// The owner at the machine, and a client who made no wrong guesses, still get in with it.
	wantStatus(t, e.do("POST", "/api/setup", asJSON(map[string]string{"code": first, "password": goodPassword}), from("127.0.0.1:1")), http.StatusNoContent)
}

// A tunnel on this host arrives from 127.0.0.1 too; its wrong codes must not
// lock out the owner at the machine.
func TestTunnelWrongCodesDoNotLockOutTheOwner(t *testing.T) {
	e := newAuthEnv(t)
	code := e.code()
	tunnel := from("127.0.0.1:5000")
	for range 5 {
		wantStatus(t, e.do("POST", "/api/setup", asJSON(map[string]string{"code": "AAAA-AAAA-AAAA-AAAA", "password": goodPassword}), tunnel, withHeader("X-Forwarded-For", "203.0.113.1")), http.StatusForbidden)
	}
	wantStatus(t, e.do("POST", "/api/setup", asJSON(map[string]string{"code": code, "password": goodPassword}), from("127.0.0.1:1")), http.StatusNoContent)
}

func TestSetupLockoutEnds(t *testing.T) {
	e := newAuthEnv(t)
	now := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	e.a.SetClock(func() time.Time { return now })
	attacker := from("203.0.113.1:1")
	for range 5 {
		wantStatus(t, e.do("POST", "/api/setup", asJSON(map[string]string{"code": "AAAA-AAAA-AAAA-AAAA", "password": goodPassword}), attacker), http.StatusForbidden)
	}
	now = now.Add(7 * time.Hour)
	wantStatus(t, e.do("POST", "/api/setup", asJSON(map[string]string{"code": e.code(), "password": goodPassword}), attacker), http.StatusNoContent)
}

// A proxy that sends no X-Forwarded-For does not let a client choose its own
// bucket with CF-Connecting-IP.
func TestCFConnectingIPIsNotRead(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	if err := e.a.SetTrustedProxies([]string{"127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	proxy := from("127.0.0.1:5000")
	for i := range 5 {
		wantStatus(t, e.login("wrong password!", proxy, withHeader("CF-Connecting-IP", fmt.Sprintf("9.9.9.%d", i))), http.StatusUnauthorized)
	}
	wantStatus(t, e.login("wrong password!", proxy, withHeader("CF-Connecting-IP", "9.9.9.99")), http.StatusTooManyRequests)
}
