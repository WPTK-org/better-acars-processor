package app_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// knownCookie is the mark a right password gives the browser, nil when there is none.
func knownCookie(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if strings.HasPrefix(strings.TrimPrefix(c.Name, "__Host-"), "bap_known") {
			return c
		}
	}
	return nil
}

// signedInBefore is a browser that has logged in, and has nothing left of it but its mark.
func (e *authEnv) signedInBefore() reqOpt {
	e.t.Helper()
	w := e.login(goodPassword, from("192.0.2.77:1"))
	wantStatus(e.t, w, http.StatusNoContent)
	c := knownCookie(w)
	if c == nil {
		return func(*http.Request) {} // the tests say what that costs
	}
	return withCookie(c)
}

// flood is one wrong password from each of many addresses, which uses up the
// tries of everyone together.
func (e *authEnv) flood() {
	for i := range 40 {
		e.login("wrong password!", from(fmt.Sprintf("203.0.113.%d:1", i+1)))
	}
}

// The owner gets in during a flood of guesses, from an address nobody has seen.
func TestKnownBrowserGetsInDuringAFlood(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	known := e.signedInBefore()
	e.flood()
	wantStatus(t, e.login(goodPassword, from("198.51.100.9:1")), http.StatusTooManyRequests) // a browser that is not known
	if got := e.login(goodPassword, from("198.51.100.9:1"), known).Code; got != http.StatusNoContent {
		t.Errorf("the owner during a flood: %d, want 204", got)
	}
	// After a restart too.
	e = e.reopen()
	e.flood()
	if got := e.login(goodPassword, from("198.51.100.10:1"), known).Code; got != http.StatusNoContent {
		t.Errorf("the owner during a flood after a restart: %d, want 204", got)
	}
}

// Behind Docker's gateway or a proxy that is not trusted everyone has one
// address, and a stranger's guesses use up its tries, but not the owner's.
func TestKnownBrowserBehindOneAddress(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	known := e.signedInBefore()
	gateway := from("172.18.0.1:40000")
	for range app.ClientFreeTries {
		wantStatus(t, e.login("wrong password!", gateway), http.StatusUnauthorized)
	}
	wantStatus(t, e.login(goodPassword, gateway), http.StatusTooManyRequests)
	if got := e.login(goodPassword, gateway, known).Code; got != http.StatusNoContent {
		t.Errorf("the owner after a stranger's five guesses: %d, want 204", got)
	}
}

// The log asks for a proxy that is not trusted to be trusted. Doing so during a
// flood makes the owner's requests HTTPS ones, and the mark the browser got
// before that still counts. The session cookie from before does not.
func TestKnownBrowserAfterTheProxyIsTrusted(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	through := func(client string) reqOpt {
		return func(r *http.Request) {
			from("172.18.0.1:40000")(r)
			withHeader("X-Forwarded-For", client)(r)
			withHeader("X-Forwarded-Proto", "https")(r)
		}
	}
	owner := through("198.51.100.9")
	w := e.login(goodPassword, owner)
	wantStatus(t, w, http.StatusNoContent)
	mark, session := knownCookie(w), sessionCookie(t, w)
	if mark == nil || mark.Name != "bap_known" {
		t.Fatalf("mark %+v", mark)
	}
	if err := e.a.SetTrustedProxies([]string{"172.18.0.1"}); err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		e.login("wrong password!", through(fmt.Sprintf("203.0.113.%d", i+1)))
	}
	wantStatus(t, e.login(goodPassword, owner), http.StatusTooManyRequests) // without the mark
	if got := e.login(goodPassword, owner, withCookie(mark)).Code; got != http.StatusNoContent {
		t.Errorf("the owner with the mark from before: %d, want 204", got)
	}
	// A mark that is worthless does not hide the true one.
	stale := withCookie(&http.Cookie{Name: "__Host-bap_known", Value: "x.y"})
	if got := e.login(goodPassword, owner, stale, withCookie(mark)).Code; got != http.StatusNoContent {
		t.Errorf("the owner with a worthless mark beside it: %d, want 204", got)
	}
	wantStatus(t, e.do("GET", "/api/status", nil, owner, withCookie(session)), http.StatusUnauthorized)
}

// The mark buys the tries of one client, wherever they come from, and no more.
func TestKnownBrowserIsLimited(t *testing.T) {
	e := newAuthEnv(t)
	now := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	e.a.SetClock(func() time.Time { return now })
	e.setUp()
	known := e.signedInBefore()
	guess := func(i int) *httptest.ResponseRecorder {
		return e.login("wrong password!", from(fmt.Sprintf("192.0.2.%d:1", i+1)), known)
	}
	for i := range app.ClientFreeTries {
		wantStatus(t, guess(i), http.StatusUnauthorized)
	}
	wantStatus(t, guess(10), http.StatusTooManyRequests)
	now = now.Add(app.ClientRetryAfter)
	wantStatus(t, guess(11), http.StatusUnauthorized)
	wantStatus(t, guess(12), http.StatusTooManyRequests)
	wantStatus(t, e.login(goodPassword, from("192.0.2.77:1"), known), http.StatusTooManyRequests) // even the right one waits
}

// A mark this program did not make, or made for another password, buys nothing.
func TestMadeUpMarkBuysNothing(t *testing.T) {
	e := newAuthEnv(t)
	owner := e.setUp()
	mark := knownCookie(e.login(goodPassword, from("192.0.2.77:1")))
	if mark == nil {
		t.Fatal("a right login gives no mark")
	}
	id, proof, _ := strings.Cut(mark.Value, ".")
	wantStatus(t, e.do("POST", "/api/password", asJSON(map[string]string{"current": goodPassword, "new": "another long password"}), withCookie(owner)), http.StatusNoContent)
	e.flood()
	stranger := from("198.51.100.9:1")
	for what, value := range map[string]string{
		"a mark from before the password was changed": mark.Value,
		"another id":  "AAAAAAAAAAAAAAAAAAAAAA." + proof,
		"no proof":    id + ".",
		"no dot":      id,
		"only a dot":  ".",
		"not base64":  id + ".!!!",
		"a cut proof": id + "." + proof[:20],
	} {
		if w := e.login("another long password", stranger, withCookie(&http.Cookie{Name: mark.Name, Value: value})); w.Code != http.StatusTooManyRequests {
			t.Errorf("%s: %d, want 429", what, w.Code)
		}
	}
}

// The mark is kept as closely as the session cookie, and is given only for the
// right password.
func TestMarkCookie(t *testing.T) {
	e := newAuthEnv(t)
	w := e.do("POST", "/api/setup", asJSON(map[string]string{"code": e.code(), "password": goodPassword}), atPort("15580"))
	c := knownCookie(w)
	if c == nil {
		t.Fatal("the setup gives no mark")
	}
	if c.Name != "bap_known_15580" || !c.HttpOnly || c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" || c.MaxAge != 400*24*60*60 {
		t.Errorf("mark %+v", c)
	}
	if err := e.a.SetTrustedProxies([]string{"192.0.2.9"}); err != nil {
		t.Fatal(err)
	}
	if err := e.a.SetAllowedHosts([]string{"bap.test"}); err != nil {
		t.Fatal(err)
	}
	c = knownCookie(e.login(goodPassword, from("192.0.2.9:1"), withHeader("X-Forwarded-For", "203.0.113.9"), withHeader("X-Forwarded-Proto", "https")))
	if c == nil || c.Name != "__Host-bap_known" || !c.Secure {
		t.Errorf("mark over HTTPS %+v", c)
	}
	w = e.login("wrong password!")
	wantStatus(t, w, http.StatusUnauthorized)
	if c := knownCookie(w); c != nil {
		t.Errorf("a wrong password gave the mark %+v", c)
	}
}

// The log names an address that forwards for others without being trusted, once,
// and not what it sent; a stranger cannot fill the log with it.
func TestUntrustedProxyIsNamedOnce(t *testing.T) {
	logs := testutil.CaptureLogs(t)
	e := newAuthEnv(t)
	e.setUp()
	const says = "is not a trusted proxy"
	forwardedFor := withHeader("X-Forwarded-For", "203.0.113.77")
	e.login(goodPassword, from("172.18.0.1:4000"))
	if strings.Contains(logs.String(), says) {
		t.Fatalf("a client without the header was named: %s", logs)
	}
	e.login(goodPassword, from("172.18.0.1:4000"), forwardedFor)
	e.login(goodPassword, from("172.18.0.1:4001"), forwardedFor)
	if n := strings.Count(logs.String(), "172.18.0.1 "+says); n != 1 {
		t.Errorf("the proxy was named %d times, want 1: %s", n, logs)
	}
	if strings.Contains(logs.String(), "203.0.113.77") {
		t.Errorf("the header was logged: %s", logs)
	}
	// Of one that is trusted there is nothing to say.
	if err := e.a.SetTrustedProxies([]string{"172.19.0.1"}); err != nil {
		t.Fatal(err)
	}
	e.login(goodPassword, from("172.19.0.1:4000"), forwardedFor)
	if strings.Contains(logs.String(), "172.19.0.1") {
		t.Error("a trusted proxy was named")
	}
	for i := range 100 {
		e.login(goodPassword, from(fmt.Sprintf("192.0.2.%d:1", i+1)), forwardedFor)
	}
	if n := strings.Count(logs.String(), says); n > 8 {
		t.Errorf("%d lines", n)
	}
}
