package app

import "net/http"

// wrongPasswordMessage is what a draft request with a wrong password is told.
const wrongPasswordMessage = "That is not the password."

// confirm checks the password a draft request carries and answers for itself
// when it is not right. A right password lets that one request write what a
// session may not write alone (see config.ApplyOpsConfirmed); nothing is
// kept of it: no session is made or extended, and no login is counted.
//
// A wrong one is counted by the limiter of the login, with the same key, so
// guesses made here and guesses made at the login share their tries and their
// waits; when the limiter says wait the answer is the one the login gives. A right
// one gives its try back as at the login. The password is hashed through the
// store's own check, in constant time, and is not written anywhere.
//
// There is no mode without a login: every route that reaches a draft needs a
// session, and a session exists only after a password was set. A store that has
// none (it cannot be reached with a session) answers like a wrong password.
func (a *Auth) confirm(w http.ResponseWriter, r *http.Request, password string) bool {
	start := a.now()
	try, wait, ok := a.limit.reserve(a.limitKey(r))
	if !ok {
		slowDown(w, wait)
		return false
	}
	done, err := a.turn(r.Context())
	if err != nil {
		authError(w, http.StatusInternalServerError, "internal", nil)
		return false
	}
	right, _, err := a.verify(password)
	done()
	if err != nil {
		authError(w, http.StatusInternalServerError, "internal", nil)
		return false
	}
	if !right {
		a.pause(r.Context(), start)
		authError(w, http.StatusForbidden, "password", map[string]any{"message": wrongPasswordMessage})
		return false
	}
	a.limit.refund(try)
	return true
}
