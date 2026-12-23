package app

import "net/http"

// TestSession makes a session without a password and returns its cookie, for
// tests of routes that only need to be signed in. It is for a plain-HTTP request.
func (h *Host) TestSession() *http.Cookie {
	a := h.Auth()
	a.mu.Lock()
	defer a.mu.Unlock()
	return &http.Cookie{Name: cookieName, Value: a.newSessionLocked()}
}

// AlwaysAllowedNames is the names allowed without being on the list.
func AlwaysAllowedNames() []string { return alwaysAllowed() }
