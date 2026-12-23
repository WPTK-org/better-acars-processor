package app

import "net/http"

// TestSession makes a session without a password and returns its cookie, for
// tests of routes that only need to be signed in. It is for a plain-HTTP request
// whose Host has no port; TestSessionAt names the Host that has one.
func (h *Host) TestSession() *http.Cookie { return h.TestSessionAt("") }

// TestSessionAt is TestSession for requests whose Host is host (a port in it is
// part of the cookie's name).
func (h *Host) TestSessionAt(host string) *http.Cookie {
	a := h.Auth()
	a.mu.Lock()
	defer a.mu.Unlock()
	return &http.Cookie{Name: sessionCookieName(host, false), Value: a.newSessionLocked()}
}

// AlwaysAllowedNames is the names allowed without being on the list.
func AlwaysAllowedNames() []string { return alwaysAllowed() }
