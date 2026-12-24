package app_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type accessView struct {
	AllowedHosts   []string
	AlwaysAllowed  []string
	TrustedProxies []string
	MetricsToken   *string
	Token          string
}

func readAccess(t *testing.T, body string) accessView {
	t.Helper()
	var v accessView
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return v
}

func TestAccessView(t *testing.T) {
	e, cookie := signedInEnv(t)
	w := e.do("GET", "/api/access", nil, withCookie(cookie))
	wantStatus(t, w, 200)
	v := readAccess(t, w.Body.String())
	if !slices.Equal(v.AllowedHosts, []string{"bap.test"}) || v.TrustedProxies == nil && !strings.Contains(w.Body.String(), `"trustedProxies"`) || v.MetricsToken != nil {
		t.Errorf("%s", w.Body)
	}
	if len(v.AlwaysAllowed) == 0 || v.AlwaysAllowed[0] != "localhost" {
		t.Errorf("always allowed %q", v.AlwaysAllowed)
	}
	if w := e.do("GET", "/api/access", nil); w.Code != 401 {
		t.Errorf("without a session: %d", w.Code)
	}
}

func TestAccessCannotRemoveCurrentHost(t *testing.T) {
	e, cookie := signedInEnv(t)
	set := func(body string, opts ...reqOpt) *httptest.ResponseRecorder {
		return e.do("POST", "/api/access", &body, append([]reqOpt{withCookie(cookie)}, opts...)...)
	}
	for _, body := range []string{`{"allowedHosts":[]}`, `{"allowedHosts":["other.example"]}`, `{"allowedHosts":["BAP.TEST.evil.example"]}`} {
		w := set(body)
		if w.Code != 422 || errorCode(t, w) != "removes_current_host" {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if hosts := e.a.AllowedHosts(); !slices.Equal(hosts, []string{"bap.test"}) {
		t.Errorf("a refused change was made: %q", hosts)
	}
	// Adding is fine, and the name is written as the program compares it.
	wantStatus(t, set(`{"allowedHosts":["Bap.Test:8080","tunnel.example","tunnel.example"]}`), 200)
	if hosts := e.a.AllowedHosts(); !slices.Equal(hosts, []string{"bap.test", "tunnel.example"}) {
		t.Errorf("allowed hosts %q", hosts)
	}
	// Another name may go while its own page is open on a different one.
	wantStatus(t, set(`{"allowedHosts":["bap.test"]}`), 200)
	// Seen through the tunnel's name, that name may not go.
	wantStatus(t, set(`{"allowedHosts":["bap.test","tunnel.example"]}`), 200)
	w := set(`{"allowedHosts":["bap.test"]}`, onHost("tunnel.example"))
	if w.Code != 422 || errorCode(t, w) != "removes_current_host" {
		t.Errorf("removing the tunnel's name from the tunnel: %d %s", w.Code, w.Body)
	}
	// A name that is allowed anyway is not on the list, so there is nothing to remove.
	wantStatus(t, set(`{"allowedHosts":["bap.test","tunnel.example"]}`, onHost("127.0.0.1:1"), withCookie(onPort(cookie, "1"))), 200)
}

// An address is allowed whether or not setup put it on the list, so it may go
// from its own page.
func TestAccessAnAddressMayGo(t *testing.T) {
	e := newAuthEnv(t)
	here := onHost("192.0.2.10:15580")
	cookie := e.setUp(here)
	if hosts := e.a.AllowedHosts(); !slices.Equal(hosts, []string{"192.0.2.10"}) {
		t.Fatalf("allowed hosts %q", hosts)
	}
	body := `{"allowedHosts":[]}`
	wantStatus(t, e.do("POST", "/api/access", &body, here, withCookie(cookie)), 200)
	if s := e.state(here, withCookie(cookie)); s != "in" {
		t.Errorf("state %s", s)
	}
}

// Behind HTTPS the cookie has another name once the proxy is trusted, so the
// answer to that change gives the browser the same session under it.
func TestTrustingTheProxyKeepsTheSession(t *testing.T) {
	e := newAuthEnv(t)
	tunnel := []reqOpt{from("127.0.0.1:9"), onHost("bap.example.test"), withHeader("X-Forwarded-Proto", "https"), withHeader("X-Forwarded-For", "203.0.113.9")}
	old := e.setUp(tunnel...)
	set := func(body string, cookie *http.Cookie) *http.Cookie {
		t.Helper()
		w := e.do("POST", "/api/access", &body, append([]reqOpt{withCookie(cookie)}, tunnel...)...)
		wantStatus(t, w, 200)
		for _, c := range w.Result().Cookies() {
			return c
		}
		return nil
	}
	if c := set(`{"allowedHosts":["bap.example.test","other.example"]}`, old); c != nil {
		t.Errorf("a change that leaves the name gave the cookie %+v", c)
	}
	now := set(`{"trustedProxies":["127.0.0.1"]}`, old)
	if now == nil || now.Name != "__Host-bap_session" || !now.Secure || !now.HttpOnly || now.Value != old.Value {
		t.Fatalf("cookie %+v", now)
	}
	if s := e.state(append([]reqOpt{withCookie(now)}, tunnel...)...); s != "in" {
		t.Errorf("state %s", s)
	}
	// The old name is never read on a request that came over HTTPS.
	if s := e.state(append([]reqOpt{withCookie(old)}, tunnel...)...); s == "in" {
		t.Error("the cookie without the prefix is read over HTTPS")
	}
	// Nor is a session moved to the weaker name.
	if c := set(`{"trustedProxies":[]}`, now); c != nil {
		t.Errorf("without the proxy: %+v", c)
	}
}

func TestAccessValidates(t *testing.T) {
	e, cookie := signedInEnv(t)
	set := func(body string) *httptest.ResponseRecorder {
		return e.do("POST", "/api/access", &body, withCookie(cookie))
	}
	for body, want := range map[string]string{
		`{"allowedHosts":["bap.test","has space"]}`:         "bad_host",
		`{"allowedHosts":["bap.test","https://x.example"]}`: "bad_host",
		`{"allowedHosts":["bap.test",""]}`:                  "bad_host",
		`{"trustedProxies":["not an address"]}`:             "bad_proxy",
		`{"trustedProxies":["10.0.0.0/33"]}`:                "bad_proxy",
		`{"trustedProxies":["10.0.0.1","bogus"]}`:           "bad_proxy",
		`{"metricsToken":"maybe"}`:                          "bad_json",
		`{"unknown":1}`:                                     "bad_json",
		`not json`:                                          "bad_json",
		`{} {}`:                                             "bad_json",
	} {
		w := set(body)
		if errorCode(t, w) != want || w.Code != map[string]int{"bad_host": 422, "bad_proxy": 422, "bad_json": 400}[want] {
			t.Errorf("%s: %d %s, want %s", body, w.Code, w.Body, want)
		}
	}
	// A change with one bad part makes none of it.
	if proxies := e.a.TrustedProxies(); len(proxies) != 0 {
		t.Errorf("proxies %q", proxies)
	}
	w := set(`{"allowedHosts":["bap.test"],"trustedProxies":["10.0.0.1","192.168.0.0/16","fd00::/8"]}`)
	wantStatus(t, w, 200)
	if proxies := e.a.TrustedProxies(); !slices.Equal(proxies, []string{"10.0.0.1/32", "192.168.0.0/16", "fd00::/8"}) {
		t.Errorf("proxies %q", proxies)
	}
}

// The change is in force at once, kept across a restart, and a key left out is
// left alone.
func TestAccessTakesEffectAndIsKept(t *testing.T) {
	e, cookie := signedInEnv(t)
	body := `{"allowedHosts":["bap.test","tunnel.example"],"trustedProxies":["198.51.100.7"]}`
	wantStatus(t, e.do("POST", "/api/access", &body, withCookie(cookie)), 200)
	if w := e.do("GET", "/api/session", nil, onHost("tunnel.example")); w.Code != 200 {
		t.Errorf("the new name: %d", w.Code)
	}
	// The proxy is believed from now on: the address behind it is the client.
	if got := e.a.ClientAddr(forwardedFrom("198.51.100.7:1", "203.0.113.9")); got.String() != "203.0.113.9" {
		t.Errorf("client %s", got)
	}
	wantStatus(t, e.do("POST", "/api/access", asJSON(map[string]string{"metricsToken": "new"}), withCookie(cookie)), 200)
	again := e.reopen()
	view := again.do("GET", "/api/access", nil, withCookie(sessionCookie(t, again.login(goodPassword))))
	v := readAccess(t, view.Body.String())
	if !slices.Equal(v.AllowedHosts, []string{"bap.test", "tunnel.example"}) || !slices.Equal(v.TrustedProxies, []string{"198.51.100.7/32"}) || v.MetricsToken == nil {
		t.Errorf("after a restart: %s", view.Body)
	}
	// Leaving a key out changes nothing; the token is kept.
	wantStatus(t, e.do("POST", "/api/access", nil, withCookie(cookie)), 200)
	if v := e.a.AllowedHosts(); len(v) != 2 || e.a.MetricsTokenHash() == nil {
		t.Errorf("a change with no keys changed %q", v)
	}
	// A second "new" replaces the token.
	first := e.a.MetricsTokenHash()
	w := e.do("POST", "/api/access", asJSON(map[string]string{"metricsToken": "new"}), withCookie(cookie))
	if v := readAccess(t, w.Body.String()); v.Token == "" || slices.Equal(first, e.a.MetricsTokenHash()) {
		t.Errorf("the token was not replaced: %s", w.Body)
	}
}

func TestAccessReadonly(t *testing.T) {
	e, cookie := signedInEnv(t)
	path := filepath.Join(e.dir, "auth.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"allowedHosts":["bap.test","tunnel.example"]}`
	w := e.do("POST", "/api/access", &body, withCookie(cookie))
	if w.Code != 409 || errorCode(t, w) != "readonly" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if hosts := e.a.AllowedHosts(); len(hosts) != 1 {
		t.Errorf("a change that was not stored is in force: %q", hosts)
	}
}

func forwardedFrom(peer, client string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = peer
	r.Header.Set("X-Forwarded-For", client)
	return r
}
