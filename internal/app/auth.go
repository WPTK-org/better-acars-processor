package app

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// The password and the sessions of the web interface. Everything here is held
// to this rule: when the stored state cannot be read, nobody gets in.
const (
	authFileName      = config.AuthFileName
	setupCodeFileName = config.SetupCodeFileName

	pbkdf2Iterations = 600000
	pbkdf2MaxStored  = 10_000_000 // a file asking for more is not one this program wrote
	passwordMin      = 12
	passwordMax      = 256

	sessionIdle     = 12 * time.Hour
	sessionAbsolute = 7 * 24 * time.Hour
	sessionMax      = 20

	setupCodeFails   = 5             // wrong codes one client may give
	setupCodeLockout = 6 * time.Hour // then it is refused on /api/setup for this long
	failureDelay     = 250 * time.Millisecond

	cookieName      = "bap_session"
	knownCookieName = "bap_known"
	// secureCookiePrefix goes before either name over HTTPS.
	secureCookiePrefix = "__Host-"
	// knownFor is how long a browser is known (see setKnown), the longest a
	// browser keeps a cookie.
	knownFor = 400 * 24 * time.Hour

	// maxProxiesTold is how many addresses the log names as proxies that are not
	// trusted, so that a stranger cannot fill it.
	maxProxiesTold = 8
)

// The states /api/session reports.
const (
	StateSetup        = "setup"
	StateSetupBlocked = "setup_blocked"
	StateLogin        = "login"
	StateIn           = "in"
)

// authFile is auth.json.
type authFile struct {
	Version        int            `json:"version"`
	PBKDF2         *pbkdf2Params  `json:"pbkdf2"`
	AllowedHosts   []string       `json:"allowedHosts"`
	TrustedProxies []string       `json:"trustedProxies"`
	MetricsToken   *metricsDigest `json:"metricsToken"`
}

type pbkdf2Params struct {
	Hash       string `json:"hash"`
	Iterations int    `json:"iterations"`
	Salt       []byte `json:"salt"`
	Key        []byte `json:"key"`
}

type metricsDigest struct {
	Hash []byte `json:"hash"`
}

type session struct{ created, lastSeen time.Time }

// Auth is the login store of one Host: the password, the sessions and the
// limits on guessing. The password and the names allowed to reach the server
// are kept in auth.json beside the config; sessions are kept in memory, so a
// restart logs everyone out.
type Auth struct {
	path, codePath string

	now        func() time.Time
	limit      *limiter
	hashSlot   chan struct{} // one request at a time uses the password (see turn)
	iterations int           // what a new hash uses
	minFailure time.Duration // a failure is not answered sooner than this
	hashes     atomic.Int64  // passwords hashed, for tests

	mu      sync.Mutex
	file    authFile
	blocked error // why auth.json cannot be used, nil when it can
	proxies []netip.Prefix
	// afterSave is a test hook, nil in production. It runs at the end of every
	// successful change, under mu, with the trusted proxies just saved and the
	// ones now held in memory.
	afterSave func(saved, trusted []string)
	sessions  map[[sha256.Size]byte]*session
	code      string                // the setup code, empty when none is open
	codeFails map[string]*codeTries // wrong codes by client key
	// proxiesTold are the addresses the log has named as sending
	// X-Forwarded-For without being trusted.
	proxiesTold map[netip.Addr]bool
}

// OpenAuth reads auth.json in dir. If it holds no password, a setup code is
// made, saved in setup-code.txt beside it and logged.
func OpenAuth(dir string) *Auth {
	a := &Auth{
		path:       filepath.Join(dir, authFileName),
		codePath:   filepath.Join(dir, setupCodeFileName),
		now:        time.Now,
		hashSlot:   make(chan struct{}, 1),
		iterations: pbkdf2Iterations,
		minFailure: failureDelay,
		sessions:   map[[sha256.Size]byte]*session{},

		proxiesTold: map[netip.Addr]bool{},
	}
	a.limit = newLimiter(func() time.Time { return a.now() })
	a.load()
	switch {
	case a.blocked != nil:
		log.Error(core.Attention("%s cannot be used, so the web interface is locked and setup is refused: %v. "+
			"Fix the file, or stop the program and run it with -reset-password, or delete the file (which also forgets the allowed host names), then start it again",
			a.path, a.blocked))
	case a.file.PBKDF2 == nil:
		a.newSetupCode()
	default:
		// Left by a start that did not finish setup.
		_ = os.Remove(a.codePath)
	}
	return a
}

// load reads the file. Only a file that does not exist means there is no
// password yet; any other trouble blocks, as a guess that "no password" was
// meant would let the first visitor in.
func (a *Auth) load() {
	a.file, a.blocked = authFile{Version: 1}, nil
	data, err := os.ReadFile(a.path)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err == nil {
		a.file, err = parseAuthFile(data)
	}
	if err != nil {
		a.file, a.blocked = authFile{Version: 1}, err
		return
	}
	a.proxies, _ = parseProxies(a.file.TrustedProxies)
}

func parseAuthFile(data []byte) (f authFile, err error) {
	if err := json.Unmarshal(data, &f); err != nil {
		return authFile{}, err
	}
	if f.Version != 1 {
		return authFile{}, fmt.Errorf("version %d is not one this program knows", f.Version)
	}
	if p := f.PBKDF2; p != nil {
		if p.Hash != "sha256" || p.Iterations < 1 || p.Iterations > pbkdf2MaxStored || len(p.Salt) != 16 || len(p.Key) != sha256.Size {
			return authFile{}, errors.New("the password entry is not valid")
		}
	}
	if m := f.MetricsToken; m != nil && len(m.Hash) != sha256.Size {
		return authFile{}, errors.New("the metrics token entry is not valid")
	}
	if _, err := parseProxies(f.TrustedProxies); err != nil {
		return authFile{}, err
	}
	return f, nil
}

// save writes f to path with write.
func (f authFile) save(path string, write func(path string, data []byte) error) error {
	// Lists are written as [], not null.
	f.AllowedHosts = append([]string{}, f.AllowedHosts...)
	f.TrustedProxies = append([]string{}, f.TrustedProxies...)
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return write(path, append(data, '\n'))
}

// saveLocked writes f as auth.json. The caller keeps a.mu.
func (a *Auth) saveLocked(f authFile) error { return f.save(a.path, core.WriteAtomic) }

// newSetupCode makes a code of 80 bits, saves it and logs it. The caller keeps
// a.mu, or is the only one with the Auth yet.
func (a *Auth) newSetupCode() {
	raw := make([]byte, 10)
	_, _ = rand.Read(raw) // never fails
	text := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
	a.code = text[0:4] + "-" + text[4:8] + "-" + text[8:12] + "-" + text[12:16]
	if err := core.WriteAtomic(a.codePath, []byte(a.code+"\n")); err != nil {
		log.Warn(core.Attention("unable to save the setup code in %s: %v", a.codePath, err))
	}
	log.Warn(core.Attention("the web interface has no password. To set one, open it and give the setup code %s (it is also in %s, and a new one is made at every start)", a.code, a.codePath))
}

// codeTries are one client's wrong setup codes.
type codeTries struct {
	fails int
	until time.Time // when the client is let in again, once it has made setupCodeFails
}

// codeLockedFor is how long the client (key) is refused on /api/setup, zero if
// it is not. The code is never changed because of wrong guesses: a client that
// could make a new one could keep the owner from ever copying the right one.
// A client that makes setupCodeFails wrong guesses waits setupCodeLockout.
func (a *Auth) codeLockedFor(key string) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.codeFails[key]
	if c == nil {
		return 0
	}
	if wait := c.until.Sub(a.now()); wait > 0 {
		return wait
	}
	if !c.until.IsZero() {
		delete(a.codeFails, key) // the wait is over
	}
	return 0
}

// checkCode compares a setup code in constant time and counts a wrong one
// against the client (key).
//
// shortcut: the counts are cleared when they hold limiterMaxClients clients, so
// a flood from that many addresses forgets its lockouts; the limiter's global
// window still holds it to a few tries an hour.
func (a *Auth) checkCode(given, key string, local bool) bool {
	given = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(given))
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.code == "" || a.file.PBKDF2 != nil {
		return false
	}
	want := strings.ReplaceAll(a.code, "-", "")
	if subtle.ConstantTimeCompare([]byte(given), []byte(want)) == 1 {
		return true
	}
	if local {
		return false // the owner at the machine is slowed by the limiter only
	}
	if a.codeFails == nil || len(a.codeFails) >= limiterMaxClients {
		a.codeFails = map[string]*codeTries{}
	}
	c := a.codeFails[key]
	if c == nil {
		c = &codeTries{}
		a.codeFails[key] = c
	}
	if c.fails++; c.fails >= setupCodeFails {
		c.until = a.now().Add(setupCodeLockout)
	}
	return false
}

// State is what /api/session says of the request.
func (a *Auth) State(r *http.Request) string {
	a.mu.Lock()
	blocked, set := a.blocked != nil, a.file.PBKDF2 != nil
	a.mu.Unlock()
	switch {
	case blocked:
		return StateSetupBlocked
	case !set:
		return StateSetup
	case a.SessionValid(r):
		return StateIn
	}
	return StateLogin
}

// ---- hashing ----

// turn waits for the one turn there is at the password, and returns what gives
// it back. One hash at a time keeps guessing from taking the whole machine. The
// turn is kept from reading the stored entry until it has been acted on (a new
// session, a new entry), so the entry cannot be replaced between the two.
func (a *Auth) turn(ctx context.Context) (done func(), err error) {
	select {
	case a.hashSlot <- struct{}{}:
		return sync.OnceFunc(func() { <-a.hashSlot }), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// derive hashes password with p. The caller has the turn.
func (a *Auth) derive(password string, p pbkdf2Params) ([]byte, error) {
	a.hashes.Add(1)
	return pbkdf2.Key(sha256.New, password, p.Salt, p.Iterations, sha256.Size)
}

// newParams hashes password with a new salt. The caller has the turn.
func (a *Auth) newParams(password string) (pbkdf2Params, error) {
	p := pbkdf2Params{Hash: "sha256", Iterations: a.iterations, Salt: make([]byte, 16)}
	_, _ = rand.Read(p.Salt) // never fails
	key, err := a.derive(password, p)
	p.Key = key
	return p, err
}

// verify reports whether password is the stored one, and the entry it was
// checked against. The caller has the turn, and keeps it until it has acted on
// the answer.
func (a *Auth) verify(password string) (ok bool, stored pbkdf2Params, err error) {
	a.mu.Lock()
	p := a.file.PBKDF2
	a.mu.Unlock()
	if p == nil {
		return false, pbkdf2Params{}, nil
	}
	if len(password) > passwordMax {
		// Never stored, and not worth hashing.
		return false, *p, nil
	}
	key, err := a.derive(password, *p)
	if err != nil {
		return false, *p, err
	}
	return subtle.ConstantTimeCompare(key, p.Key) == 1, *p, nil
}

// rehash stores password again with the current cost, if the entry it was
// checked against is older than that. The caller has had the turn since that
// check, so the entry is still the stored one.
func (a *Auth) rehash(password string, old pbkdf2Params) {
	if old.Iterations >= a.iterations {
		return
	}
	fresh, err := a.newParams(password)
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	next := a.file
	next.PBKDF2 = &fresh
	if err := a.saveLocked(next); err != nil {
		log.Warn(core.Attention("unable to store the password with the new cost: %v", err))
		return
	}
	a.file = next
}

// passwordProblem is the error code for a password that cannot be set, and its
// detail.
func passwordProblem(password string) (code string, detail map[string]any) {
	switch {
	case len(password) < passwordMin:
		return "password_short", map[string]any{"min": passwordMin}
	case len(password) > passwordMax:
		return "password_long", map[string]any{"max": passwordMax}
	}
	return "", nil
}

// ---- sessions ----

func hashToken(token string) [sha256.Size]byte { return sha256.Sum256([]byte(token)) }

// newSessionLocked makes a session and returns its token, which is not stored
// anywhere but in the cookie. At most sessionMax are kept; the oldest goes.
func (a *Auth) newSessionLocked() string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // never fails
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := a.now()
	// Dead sessions go first, so they never push out a live one.
	for key, s := range a.sessions {
		if now.Sub(s.lastSeen) >= sessionIdle || now.Sub(s.created) >= sessionAbsolute {
			delete(a.sessions, key)
		}
	}
	for len(a.sessions) >= sessionMax {
		var oldest [sha256.Size]byte
		var oldestAt time.Time
		first := true
		for key, s := range a.sessions {
			if first || s.created.Before(oldestAt) {
				oldest, oldestAt, first = key, s.created, false
			}
		}
		delete(a.sessions, oldest)
	}
	a.sessions[hashToken(token)] = &session{created: now, lastSeen: now}
	return token
}

// SessionValid reports whether r carries the cookie of a live session, and
// counts the request as use of it.
func (a *Auth) SessionValid(r *http.Request) bool {
	token, ok := a.sessionToken(r)
	if !ok {
		return false
	}
	key := hashToken(token)
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[key]
	if s == nil {
		return false
	}
	now := a.now()
	if now.Sub(s.lastSeen) >= sessionIdle || now.Sub(s.created) >= sessionAbsolute {
		delete(a.sessions, key)
		return false
	}
	s.lastSeen = now
	return true
}

// cookieNameFor is the name of the session cookie for r. A browser keeps
// cookies by host name and path, not port, so two programs on one machine would
// share one cookie and sign each other out. The port of the request's Host (1 to
// 5 digits) is part of the name; a Host without one keeps the plain name. The
// name is fixed text and digits only.
func (a *Auth) cookieNameFor(r *http.Request) string {
	return sessionCookieName(r.Host, a.Secure(r))
}

func sessionCookieName(host string, secure bool) string {
	return cookieNameOn(cookieName, host, secure)
}

// cookieNameOn is the name of the cookie name for a request to host.
func cookieNameOn(name, host string, secure bool) string {
	if secure {
		name = secureCookiePrefix + name
	}
	if _, port, err := net.SplitHostPort(host); err == nil && validPortText(port) {
		name += "_" + port
	}
	return name
}

// validPortText reports whether s is 1 to 5 ASCII digits.
func validPortText(s string) bool {
	if s == "" || len(s) > 5 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func (a *Auth) sessionToken(r *http.Request) (string, bool) {
	c, err := r.Cookie(a.cookieNameFor(r))
	if err != nil || c.Value == "" {
		return "", false
	}
	return c.Value, true
}

// setCookie gives w the cookie of a session, or with an empty token one that
// removes it.
func (a *Auth) setCookie(w http.ResponseWriter, r *http.Request, token string) {
	a.setCookieNamed(w, r, cookieName, token, sessionAbsolute)
}

// setCookieNamed gives w a cookie that lasts for lasts, or with an empty value
// one that removes it.
func (a *Auth) setCookieNamed(w http.ResponseWriter, r *http.Request, name, value string, lasts time.Duration) {
	secure := a.Secure(r)
	c := &http.Cookie{ //nolint:gosec // Secure is set from the request: a plain-HTTP local address cannot keep a Secure cookie
		Name:     cookieNameOn(name, r.Host, secure),
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
		MaxAge:   int(lasts / time.Second),
	}
	if value == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

// ---- known browsers ----

// setKnown marks the browser of r as one the right password came from. The mark
// is no session and opens nothing: all it does is give the browser tries of its
// own at the password (see limitKey). It is a random id and the proof that this
// program made it, so nothing is kept of it here.
func (a *Auth) setKnown(w http.ResponseWriter, r *http.Request) {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw) // never fails
	id := base64.RawURLEncoding.EncodeToString(raw)
	a.setCookieNamed(w, r, knownCookieName, id+"."+base64.RawURLEncoding.EncodeToString(a.knownProof(id)), knownFor)
}

// knownProof is the proof that goes with id, nil while there is no password. Its
// key is the stored hash of the password, so a new password makes every mark
// given before it worthless. The mark does not help to guess the password
// without this program: that takes the salt, which is only in auth.json.
func (a *Auth) knownProof(id string) []byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.file.PBKDF2 == nil {
		return nil
	}
	mac := hmac.New(sha256.New, a.file.PBKDF2.Key)
	mac.Write([]byte("known browser " + id))
	return mac.Sum(nil)
}

// knownBrowser is the id in the mark r carries, when the mark is a true one.
func (a *Auth) knownBrowser(r *http.Request) (id string, ok bool) {
	c, err := r.Cookie(cookieNameOn(knownCookieName, r.Host, a.Secure(r)))
	if err != nil {
		return "", false
	}
	id, given, _ := strings.Cut(c.Value, ".")
	proof, err := base64.RawURLEncoding.DecodeString(given)
	want := a.knownProof(id)
	return id, err == nil && want != nil && hmac.Equal(proof, want)
}

// endSession removes the session of r on the server.
func (a *Auth) endSession(r *http.Request) {
	if token, ok := a.sessionToken(r); ok {
		a.mu.Lock()
		delete(a.sessions, hashToken(token))
		a.mu.Unlock()
	}
}

// ---- the request's address ----

// Secure reports whether r came over HTTPS: itself, or through a trusted proxy
// that says so.
func (a *Auth) Secure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return a.fromTrustedProxy(r) && lastForwardedProto(r) == "https"
}

// lastForwardedProto is the last X-Forwarded-Proto value, the one the nearest
// proxy added; the ones before it can be set by the client.
func lastForwardedProto(r *http.Request) string {
	names := strings.Split(strings.Join(r.Header.Values("X-Forwarded-Proto"), ","), ",")
	return strings.ToLower(strings.TrimSpace(names[len(names)-1]))
}

func (a *Auth) fromTrustedProxy(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	return err == nil && a.isTrusted(peer.Addr())
}

func (a *Auth) isTrusted(addr netip.Addr) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.ContainsFunc(a.proxies, func(p netip.Prefix) bool { return p.Contains(addr.Unmap()) })
}

// ClientAddr is the address a request is held to: the peer, or, when the peer
// is a trusted proxy, the client it names in X-Forwarded-For (the last name in
// that list that is not a trusted proxy). Cloudflare and cloudflared put the
// real client last in that list, and a client's own CF-Connecting-IP passes
// through any other proxy, so it is not read.
// The invalid address is returned for a peer that cannot be read.
func (a *Auth) ClientAddr(r *http.Request) netip.Addr {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	if !a.isTrusted(peer.Addr()) {
		if r.Header.Get("X-Forwarded-For") != "" {
			a.tellProxy(peer.Addr().Unmap())
		}
		return peer.Addr()
	}
	names := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(names) - 1; i >= 0; i-- {
		given, err := netip.ParseAddr(strings.TrimSpace(names[i]))
		if err != nil {
			break
		}
		if !a.isTrusted(given) {
			return given
		}
	}
	return peer.Addr()
}

// tellProxy names in the log, once, an address that sends X-Forwarded-For and is
// not a trusted proxy: when it is one, everyone behind it is counted as one
// client. What the header says is not logged, as anyone can write it.
func (a *Auth) tellProxy(addr netip.Addr) {
	a.mu.Lock()
	tell := !a.proxiesTold[addr] && len(a.proxiesTold) < maxProxiesTold
	if tell {
		a.proxiesTold[addr] = true
	}
	a.mu.Unlock()
	if tell {
		log.Warn(core.Attention("a request to log in from %s carries X-Forwarded-For, but %s is not a trusted proxy. "+
			"If it is your reverse proxy or tunnel, add it in Settings, Login and access: until then everyone behind it shares one limit on wrong passwords", addr, addr))
	}
}

// limitKey is the limiter bucket of a request, and whether the bucket stands
// alone: the global window does not hold it and a setup lockout does not reach
// it, but its own limit applies. That is so for
//
//   - a browser the right password came from before (setKnown), whatever address
//     it comes from now: a flood of guesses, or strangers who arrive from the same
//     address as the owner, use up their own tries and not the owner's;
//   - a local request (isLocal): from a loopback peer that carries no header a
//     proxy adds, so it was not relayed for someone else.
func (a *Auth) limitKey(r *http.Request) (key string, alone bool) {
	key = clientKey(a.ClientAddr(r))
	if id, ok := a.knownBrowser(r); ok {
		return "browser|" + id, true
	}
	local := isLocal(r)
	if local {
		// A tunnel on this host also arrives from 127.0.0.1, so before any
		// proxy is trusted its clients share that address; the owner at the
		// machine must not share their tries.
		key += "|local"
	}
	return key, local
}

// ---- what the edge reads: allowed host names, proxies, metrics token ----

var errBadHost = errors.New("not a host name")

// AllowedHosts are the names stored in auth.json, besides the ones that are
// always allowed.
func (a *Auth) AllowedHosts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.file.AllowedHosts)
}

// SetAllowedHosts replaces the allowed names and stores them. A name is
// lower-cased and has no port.
func (a *Auth) SetAllowedHosts(hosts []string) error {
	clean, bad, ok := cleanHosts(hosts)
	if !ok {
		return fmt.Errorf("%q: %w", bad, errBadHost)
	}
	return a.update(func(f *authFile) { f.AllowedHosts = clean })
}

// cleanHosts normalises and de-duplicates host names. When one is not a name
// it returns that one as given, and ok false.
func cleanHosts(given []string) (clean []string, bad string, ok bool) {
	for _, g := range given {
		host := NormalizeHost(g)
		if host == "" {
			return nil, g, false
		}
		if !slices.Contains(clean, host) {
			clean = append(clean, host)
		}
	}
	return clean, "", true
}

// proxyStrings writes prefixes the way auth.json keeps them.
func proxyStrings(prefixes []netip.Prefix) []string {
	out := make([]string, len(prefixes))
	for i, p := range prefixes {
		out[i] = p.String()
	}
	return out
}

// TrustedProxies are the addresses and ranges whose forwarding headers are
// believed.
func (a *Auth) TrustedProxies() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.file.TrustedProxies)
}

// SetTrustedProxies replaces the trusted proxies, each an address or a range
// such as 10.0.0.0/8, and stores them.
func (a *Auth) SetTrustedProxies(proxies []string) error {
	prefixes, err := parseProxies(proxies)
	if err != nil {
		return err
	}
	return a.update(func(f *authFile) { f.TrustedProxies = proxyStrings(prefixes) })
}

// MetricsTokenHash is the SHA-256 of the metrics token, nil when there is
// none.
func (a *Auth) MetricsTokenHash() []byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.file.MetricsToken == nil {
		return nil
	}
	return slices.Clone(a.file.MetricsToken.Hash)
}

// SetMetricsTokenHash stores the hash of a new metrics token, or with nil
// removes the token.
func (a *Auth) SetMetricsTokenHash(hash []byte) error {
	if hash != nil && len(hash) != sha256.Size {
		return errors.New("a metrics token hash is a SHA-256")
	}
	return a.update(func(f *authFile) {
		f.MetricsToken = nil
		if hash != nil {
			f.MetricsToken = &metricsDigest{Hash: slices.Clone(hash)}
		}
	})
}

// CheckMetricsToken reports whether token is the metrics token, in constant
// time.
func (a *Auth) CheckMetricsToken(token string) bool {
	want := a.MetricsTokenHash()
	sum := sha256.Sum256([]byte(token))
	return want != nil && subtle.ConstantTimeCompare(sum[:], want) == 1
}

// update changes the file's contents and stores them; the change is dropped if
// storing fails. Nothing is stored while the file is blocked. The trusted
// proxies in memory follow the file, in the same critical section.
func (a *Auth) update(change func(*authFile)) error {
	return a.updateChecked(func(f *authFile) error { change(f); return nil })
}

// updateChecked is update for a change that may refuse, with the file as it is
// at that moment: the refusal stores nothing.
func (a *Auth) updateChecked(change func(*authFile) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.blocked != nil {
		return a.blocked
	}
	next := a.file
	if err := change(&next); err != nil {
		return err
	}
	if err := a.saveLocked(next); err != nil {
		return err
	}
	a.file = next
	a.proxies, _ = parseProxies(next.TrustedProxies) // written by this program, so valid
	if a.afterSave != nil {
		a.afterSave(slices.Clone(next.TrustedProxies), proxyStrings(a.proxies))
	}
	return nil
}

func parseProxies(proxies []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(proxies))
	for _, text := range proxies {
		text = strings.TrimSpace(text)
		prefix, err := netip.ParsePrefix(text)
		if err != nil {
			addr, addrErr := netip.ParseAddr(text)
			if addrErr != nil {
				return nil, fmt.Errorf("%q is not an address or a range such as 10.0.0.0/8", text)
			}
			prefix = netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen())
		}
		out = append(out, prefix.Masked())
	}
	return out, nil
}

// NormalizeHost lower-cases a Host header and drops its port. It returns ""
// for anything that is not an address or a plain name.
func NormalizeHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if name, port, err := net.SplitHostPort(host); err == nil && port != "" && strings.Trim(port, "0123456789") == "" {
		host = name
	}
	host = strings.TrimSuffix(strings.Trim(host, "[]"), ".")
	if host == "" || len(host) > 253 {
		return ""
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return host
	}
	for _, c := range host {
		letter, digit := c >= 'a' && c <= 'z', c >= '0' && c <= '9'
		if !letter && !digit && c != '-' && c != '.' && c != '_' {
			return ""
		}
	}
	return host
}

// ---- -reset-password ----

// ResetPassword removes the password from auth.json in dir and says so on w. It
// leaves the allowed hosts, trusted proxies and metrics token. It returns the
// exit code. The program must be stopped: a running one holds its own copy.
func ResetPassword(w io.Writer, dir string) int {
	path := filepath.Join(dir, authFileName)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		_, _ = fmt.Fprintf(w, "%s does not exist, so there is no password to remove\n", path)
		return 0
	}
	var f authFile
	if err == nil {
		f, err = parseAuthFile(data)
	}
	if err != nil {
		_, _ = fmt.Fprintf(w, "%s cannot be read, so nothing was changed: %v\nFix or delete the file by hand, then start the program.\n", path, err)
		return 1
	}
	f.PBKDF2 = nil
	// With the access the file has: whoever runs this, an administrator or root,
	// may not be the account the program runs as, which has to read it.
	if err := f.save(path, core.ReplaceFile); err != nil {
		_, _ = fmt.Fprintf(w, "unable to write %s: %v\n", path, err)
		return 1
	}
	_, _ = fmt.Fprintf(w, "The password is removed. Stop any running program, then start it: it prints a setup code to set a new password. The allowed host names are kept.\n")
	return 0
}
