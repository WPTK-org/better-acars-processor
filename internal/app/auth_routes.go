package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// authBodyMax is the largest body of setup, login and password change.
const authBodyMax = 1 << 10

// Auth is the login store of the Host. It is made, and a setup code logged, the
// first time it is asked for: when the server starts, or at the first request
// that needs it, so a Host whose routes are only made, as in many tests, writes
// nothing.
func (h *Host) Auth() *Auth {
	h.authOnce.Do(func() {
		h.auth = OpenAuth(h.configDir())
	})
	return h.auth
}

// registerAuthRoutes adds the routes of login. The gate that puts the other
// routes behind a session is not here.
func (h *Host) registerAuthRoutes(mux *http.ServeMux) {
	route := func(serve func(*Auth, http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { serve(h.Auth(), w, r) }
	}
	mux.HandleFunc("GET /api/session", route((*Auth).serveSession))
	mux.HandleFunc("POST /api/setup", route((*Auth).serveSetup))
	mux.HandleFunc("POST /api/login", route((*Auth).serveLogin))
	mux.HandleFunc("POST /api/logout", route((*Auth).serveLogout))
	mux.HandleFunc("POST /api/password", route((*Auth).servePassword))
}

// authReply writes a JSON answer.
func authReply(w http.ResponseWriter, status int, body map[string]any) {
	w.Header().Set("Cache-Control", "no-store")
	if body == nil {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body) // the client went away
}

func authError(w http.ResponseWriter, status int, code string, extra map[string]any) {
	body := map[string]any{"error": code}
	for k, v := range extra {
		body[k] = v
	}
	authReply(w, status, body)
}

// slowDown answers a request that used up its tries.
func slowDown(w http.ResponseWriter, wait time.Duration) {
	seconds := int(math.Ceil(wait.Seconds()))
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	authError(w, http.StatusTooManyRequests, "slow_down", map[string]any{"retryAfter": seconds})
}

// readBody reads a JSON body of at most authBodyMax bytes into v, and answers
// for itself when it cannot.
func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	return readBodyUpTo(w, r, authBodyMax, v)
}

// readBodyUpTo is readBody for a body of at most limit bytes.
func readBodyUpTo(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		authError(w, http.StatusRequestEntityTooLarge, "too_large", nil)
		return false
	}
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err = dec.Decode(v); err == nil && dec.More() {
			err = errors.New("more than one value")
		}
	}
	if err != nil {
		authError(w, http.StatusBadRequest, "bad_json", nil)
		return false
	}
	return true
}

// pause waits until minFailure has passed since start, so a fast machine does
// not make guessing faster.
func (a *Auth) pause(ctx context.Context, start time.Time) {
	if wait := a.minFailure - a.now().Sub(start); wait > 0 {
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
		}
	}
}

// failed answers a wrong guess no sooner than minFailure after it was made.
func (a *Auth) failed(ctx context.Context, start time.Time, w http.ResponseWriter, status int, code string) {
	a.pause(ctx, start)
	authError(w, status, code, nil)
}

// state of the file, answered the same way by every route.
func (a *Auth) refuseUnlessSetupOpen(w http.ResponseWriter) bool {
	a.mu.Lock()
	blocked, set := a.blocked != nil, a.file.PBKDF2 != nil
	a.mu.Unlock()
	switch {
	case blocked:
		authError(w, http.StatusConflict, "setup_blocked", nil)
	case set:
		authError(w, http.StatusConflict, "already_set", nil)
	default:
		return false
	}
	return true
}

func (a *Auth) serveSession(w http.ResponseWriter, r *http.Request) {
	authReply(w, http.StatusOK, map[string]any{"state": a.State(r)})
}

func (a *Auth) serveSetup(w http.ResponseWriter, r *http.Request) {
	start := a.now()
	var body struct{ Code, Password string }
	if !readBody(w, r, &body) || a.refuseUnlessSetupOpen(w) {
		return
	}
	key, alone := a.limitKey(r)
	if wait := a.codeLockedFor(key); !alone && wait > 0 {
		slowDown(w, wait)
		return
	}
	try, wait, ok := a.limit.reserve(key, alone)
	if !ok {
		slowDown(w, wait)
		return
	}
	if !a.checkCode(body.Code, try.key, alone) {
		a.failed(r.Context(), start, w, http.StatusForbidden, "bad_code")
		return
	}
	a.limit.refund(try)
	if code, extra := passwordProblem(body.Password); code != "" {
		authError(w, http.StatusBadRequest, code, extra)
		return
	}
	done, err := a.turn(r.Context())
	if err != nil {
		authError(w, http.StatusInternalServerError, "internal", nil)
		return
	}
	defer done()
	params, err := a.newParams(body.Password)
	if err != nil {
		authError(w, http.StatusInternalServerError, "internal", nil)
		return
	}
	a.mu.Lock()
	if a.blocked != nil || a.file.PBKDF2 != nil {
		a.mu.Unlock()
		a.refuseUnlessSetupOpen(w)
		return
	}
	next := a.file
	next.PBKDF2 = &params
	// The name this request came in by, such as a tunnel's, is allowed from now on.
	if host := NormalizeHost(r.Host); host != "" {
		next.AllowedHosts = append([]string{host}, slices.DeleteFunc(slices.Clone(next.AllowedHosts), func(h string) bool { return h == host })...)
	}
	if err := a.saveLocked(next); err != nil {
		a.mu.Unlock()
		log.Error(core.Attention("unable to store the password in %s: %v", a.path, err))
		authError(w, http.StatusConflict, "readonly", map[string]any{"reason": "auth.json cannot be written"})
		return
	}
	a.file, a.code, a.codeFails = next, "", nil
	token := a.newSessionLocked()
	a.mu.Unlock()
	if err := os.Remove(a.codePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Warn(core.Attention("unable to delete %s: %v", a.codePath, err))
	}
	a.setCookie(w, r, token)
	a.setKnown(w, r)
	authReply(w, http.StatusNoContent, nil)
}

func (a *Auth) serveLogin(w http.ResponseWriter, r *http.Request) {
	start := a.now()
	var body struct{ Password string }
	if !readBody(w, r, &body) {
		return
	}
	a.mu.Lock()
	blocked, set := a.blocked != nil, a.file.PBKDF2 != nil
	a.mu.Unlock()
	if blocked {
		authError(w, http.StatusConflict, "setup_blocked", nil)
		return
	}
	if !set {
		authError(w, http.StatusConflict, "setup_first", nil)
		return
	}
	try, wait, ok := a.limit.reserve(a.limitKey(r))
	if !ok {
		slowDown(w, wait)
		return
	}
	done, err := a.turn(r.Context())
	if err != nil {
		authError(w, http.StatusInternalServerError, "internal", nil)
		return
	}
	defer done()
	right, stored, err := a.verify(body.Password)
	if err != nil {
		authError(w, http.StatusInternalServerError, "internal", nil)
		return
	}
	if !right {
		done() // nobody waits for the pause of a wrong guess
		a.failed(r.Context(), start, w, http.StatusUnauthorized, "wrong")
		return
	}
	a.limit.refund(try)
	a.rehash(body.Password, stored)
	a.mu.Lock()
	token := a.newSessionLocked()
	a.mu.Unlock()
	a.setCookie(w, r, token)
	a.setKnown(w, r)
	authReply(w, http.StatusNoContent, nil)
}

func (a *Auth) serveLogout(w http.ResponseWriter, r *http.Request) {
	if !a.SessionValid(r) {
		authError(w, http.StatusUnauthorized, "login", nil)
		return
	}
	a.endSession(r)
	a.setCookie(w, r, "")
	authReply(w, http.StatusNoContent, nil)
}

func (a *Auth) servePassword(w http.ResponseWriter, r *http.Request) {
	start := a.now()
	if !a.SessionValid(r) {
		authError(w, http.StatusUnauthorized, "login", nil)
		return
	}
	var body struct{ Current, New string }
	if !readBody(w, r, &body) {
		return
	}
	try, wait, ok := a.limit.reserve(a.limitKey(r))
	if !ok {
		slowDown(w, wait)
		return
	}
	done, err := a.turn(r.Context())
	if err != nil {
		authError(w, http.StatusInternalServerError, "internal", nil)
		return
	}
	defer done()
	right, _, err := a.verify(body.Current)
	if err != nil {
		authError(w, http.StatusInternalServerError, "internal", nil)
		return
	}
	if !right {
		done()
		a.failed(r.Context(), start, w, http.StatusUnauthorized, "wrong")
		return
	}
	a.limit.refund(try)
	if code, extra := passwordProblem(body.New); code != "" {
		authError(w, http.StatusBadRequest, code, extra)
		return
	}
	params, err := a.newParams(body.New)
	if err != nil {
		authError(w, http.StatusInternalServerError, "internal", nil)
		return
	}
	a.mu.Lock()
	next := a.file
	next.PBKDF2 = &params
	if err := a.saveLocked(next); err != nil {
		a.mu.Unlock()
		log.Error(core.Attention("unable to store the new password in %s: %v", a.path, err))
		authError(w, http.StatusConflict, "readonly", map[string]any{"reason": "auth.json cannot be written"})
		return
	}
	a.file = next
	// Whoever knew the old password, or held a session made with it, is out.
	clear(a.sessions)
	token := a.newSessionLocked()
	a.mu.Unlock()
	a.setCookie(w, r, token)
	a.setKnown(w, r)
	authReply(w, http.StatusNoContent, nil)
}
