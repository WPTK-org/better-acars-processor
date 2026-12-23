package app_test

import (
	"crypto/tls"
	"net/http"
	"testing"
)

// onPort is the cookie as a browser holds it for the program on that port.
func onPort(c *http.Cookie, port string) *http.Cookie {
	return &http.Cookie{Name: c.Name + "_" + port, Value: c.Value}
}

func atPort(port string) reqOpt { return onHost("127.0.0.1:" + port) }

// Two programs on one machine, reached on two ports under one host name, must
// not share a session cookie: the browser does not tell ports apart.
func TestSessionCookieNamesCarryThePort(t *testing.T) {
	one, two := newAuthEnv(t), newAuthEnv(t)
	c1 := one.setUp(atPort("1111"))
	c2 := two.setUp(atPort("2222"))
	if c1.Name != "bap_session_1111" || c2.Name != "bap_session_2222" {
		t.Fatalf("names %q and %q", c1.Name, c2.Name)
	}
	// A browser holding both sends both to either program.
	if got := one.state(atPort("1111"), withCookie(c1), withCookie(c2)); got != "in" {
		t.Errorf("program 1111 with both cookies: %q", got)
	}
	if got := two.state(atPort("2222"), withCookie(c1), withCookie(c2)); got != "in" {
		t.Errorf("program 2222 with both cookies: %q", got)
	}
	// The cookie of the other port does not count, whatever its value.
	if got := two.state(atPort("2222"), withCookie(c1)); got != "login" {
		t.Errorf("program 2222 with only the 1111 cookie: %q", got)
	}
	// Even a real token of the other program under the other port's name.
	if got := one.state(atPort("1111"), withCookie(&http.Cookie{Name: "bap_session_2222", Value: c1.Value})); got != "login" {
		t.Errorf("program 1111 with its token under 2222's name: %q", got)
	}
	// The name, not the value, decides: 2222 given 1111's own token under 1111's name.
	if got := two.state(atPort("2222"), withCookie(&http.Cookie{Name: "bap_session_1111", Value: c2.Value})); got != "login" {
		t.Errorf("program 2222 with its token under 1111's name: %q", got)
	}
}

func TestSessionCookieNameFromHost(t *testing.T) {
	secureTLS := func(r *http.Request) { r.TLS = &tls.ConnectionState{} }
	cases := []struct {
		host    string
		opts    []reqOpt
		want    string
		refused bool // the allowlist refuses this Host at login (421): it names no cookie there
	}{
		{"", nil, "bap_session", true},
		{"bap.test", nil, "bap_session", false},
		{"bap.test:8443", nil, "bap_session_8443", false},
		{"127.0.0.1:1", nil, "bap_session_1", false},
		{"127.0.0.1:65535", nil, "bap_session_65535", false},
		{"[::1]:15580", nil, "bap_session_15580", false},
		// An out-of-range port still names an allowed host: it logs in, under the plain name.
		{"bap.test:123456", nil, "bap_session", false},
		{"bap.test:80a", nil, "bap_session", true},
		{"bap.test:", nil, "bap_session", true},
		{"bap.test:+80", nil, "bap_session", true},
		{"bap.test:\u0663\u0663", nil, "bap_session", true},
		{"example.test:8443", []reqOpt{secureTLS}, "__Host-bap_session_8443", false},
		{"example.test", []reqOpt{secureTLS}, "__Host-bap_session", false},
	}
	for _, tc := range cases {
		// Set-up accepts any Host, so every row, refused or not, shows the name the Host gives.
		fresh := newAuthEnv(t)
		w := fresh.do("POST", "/api/setup", asJSON(map[string]string{"code": fresh.code(), "password": goodPassword}), append([]reqOpt{onHost(tc.host)}, tc.opts...)...)
		wantStatus(t, w, http.StatusNoContent)
		if got := sessionCookie(t, w).Name; got != tc.want {
			t.Errorf("Host %q: set-up cookie %q, want %q", tc.host, got, tc.want)
		}

		e := newAuthEnv(t)
		w = e.do("POST", "/api/setup", asJSON(map[string]string{"code": e.code(), "password": goodPassword}), append([]reqOpt{onHost("bap.test")}, tc.opts...)...)
		wantStatus(t, w, http.StatusNoContent)
		if err := e.a.SetAllowedHosts([]string{"bap.test", "example.test"}); err != nil {
			t.Fatal(err)
		}
		login := e.login(goodPassword, append([]reqOpt{onHost(tc.host)}, tc.opts...)...)
		if tc.refused {
			// A Host the allowlist refuses is refused as before: it names no cookie.
			if login.Code != http.StatusMisdirectedRequest {
				t.Errorf("Host %q: login %d, want %d", tc.host, login.Code, http.StatusMisdirectedRequest)
			}
			continue
		}
		if login.Code != http.StatusOK && login.Code != http.StatusNoContent {
			t.Errorf("Host %q: login %d", tc.host, login.Code)
			continue
		}
		if got := sessionCookie(t, login).Name; got != tc.want {
			t.Errorf("Host %q: cookie %q, want %q", tc.host, got, tc.want)
		}
	}
}

func TestSessionCookieNameThroughATrustedProxy(t *testing.T) {
	e := newAuthEnv(t)
	e.setUp()
	if err := e.a.SetTrustedProxies([]string{"192.0.2.0/24"}); err != nil {
		t.Fatal(err)
	}
	if err := e.a.SetAllowedHosts([]string{"example.test"}); err != nil {
		t.Fatal(err)
	}
	c := sessionCookie(t, e.login(goodPassword, from("192.0.2.9:1"), withHeader("X-Forwarded-Proto", "https"), onHost("example.test:8443")))
	if c.Name != "__Host-bap_session_8443" || !c.Secure {
		t.Errorf("cookie %+v", c)
	}
}

func TestLogoutClearsOnlyThePortsCookie(t *testing.T) {
	e := newAuthEnv(t)
	c := e.setUp(atPort("1111"))
	w := e.do("POST", "/api/logout", nil, atPort("1111"), withCookie(c))
	wantStatus(t, w, http.StatusNoContent)
	got := w.Result().Cookies()
	if len(got) != 1 {
		t.Fatalf("cookies %v", got)
	}
	x := got[0]
	if x.Name != "bap_session_1111" || x.MaxAge >= 0 || x.Path != "/" || !x.HttpOnly || x.SameSite != http.SameSiteStrictMode || x.Domain != "" {
		t.Errorf("cleared cookie %+v", x)
	}
}
