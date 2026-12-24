package app

import (
	"net/http"
	"net/netip"
	"time"
)

// Hooks for the tests of the login store in app_test. Call them before the
// Auth is used.

// SetClock replaces the time the Auth and its limiter see.
func (a *Auth) SetClock(now func() time.Time) { a.now = now }

// SetIterations sets the cost of a new password hash, so tests are not slow.
func (a *Auth) SetIterations(n int) { a.iterations = n }

// SetMinFailure sets how long a wrong guess takes to be answered.
func (a *Auth) SetMinFailure(d time.Duration) { a.minFailure = d }

// Hashes is how many passwords have been hashed.
func (a *Auth) Hashes() int64 { return a.hashes.Load() }

// LimiterClientKey is the key a client address is limited by.
func LimiterClientKey(addr string) string { return clientKey(netip.MustParseAddr(addr)) }

// The limiter's bounds for one client.
const (
	ClientFreeTries  = clientFreeTries
	ClientRetryAfter = clientRetryAfter
)

// AfterSave sets a function that runs inside every access change of this Auth,
// under its lock, with the trusted proxies just saved and the ones now in
// memory; nil removes it.
func (a *Auth) AfterSave(f func(saved, trusted []string)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.afterSave = f
}

// Confirm is confirm, for the test of a password change under way.
func (a *Auth) Confirm(w http.ResponseWriter, r *http.Request, password string) bool {
	return a.confirm(w, r, password)
}
