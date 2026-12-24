package app

import (
	"context"
	"mime"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
)

// The edge is everything that happens to a request before a route sees it: the
// Host check against DNS rebinding, the cross-site checks, the headers, the
// session gate and the limits on writes. The rules are in the plan's API
// contract ("Edge rules, applied in this order").
const (
	// contentSecurityPolicy lets a page load only its own files and nothing
	// inline, and makes the browser check every string that reaches a script.
	contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; " +
		"connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; require-trusted-types-for 'script'"

	// bodyMax is the largest body of any write. Login, setup and password change
	// keep a smaller one of their own.
	bodyMax = 1 << 20
	// writesPerSecond is how many writes one session may make in a second.
	writesPerSecond = 20

	// rewrittenHostMessage is what a write is told whose Origin is not the Host it
	// asks for. Besides a page of another site, a proxy that puts its own Host in
	// the place of the browser's does that, and its owner cannot tell.
	// labels.json has it for the login page.
	rewrittenHostMessage = "The program refused this because the address it was asked for is not the one in your browser. A reverse proxy in front of it must pass on the Host the browser sent; for nginx: proxy_set_header Host $http_host;"
)

// sessionKey marks a request context whose request carried a live session.
type sessionKey struct{}

// hasSession reports whether the edge found a live session on r.
func hasSession(r *http.Request) bool {
	ok, _ := r.Context().Value(sessionKey{}).(bool)
	return ok
}

// rule is who may use a route.
type rule int

const (
	// ruleSession is the default: a route nobody has decided about needs a session.
	ruleSession rule = iota
	// ruleOpen answers without a session: the pages, the login routes and /healthz.
	ruleOpen
	// ruleMetrics answers to a session or the metrics token; the
	// route itself checks which.
	ruleMetrics
)

// shellPaths are the pages. They hold no data, and they are what shows the login.
var shellPaths = []string{"/", "/pipeline", "/replay", "/messages", "/settings", "/login"}

// isShell reports whether r asks for a page or an asset: the files of the web
// interface, which hold nothing of the user's.
func isShell(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	p := r.URL.Path
	if slices.Contains(shellPaths, p) {
		return true
	}
	// A path that is not its own clean form is redirected by the mux, not served.
	return strings.HasPrefix(p, "/assets/") && !strings.Contains(p, "..") && !strings.Contains(p, "//")
}

// isGet is true for GET and HEAD: the mux serves a GET route to both.
func isGet(r *http.Request) bool {
	return r.Method == http.MethodGet || r.Method == http.MethodHead
}

// ruleFor decides who may use the route r asks for. Everything not named here
// needs a session, so a route added without a decision is closed.
func ruleFor(r *http.Request) rule {
	switch {
	case isShell(r):
		return ruleOpen
	case isGet(r) && r.URL.Path == "/api/session",
		r.Method == http.MethodPost && (r.URL.Path == "/api/setup" || r.URL.Path == "/api/login"),
		isGet(r) && r.URL.Path == "/healthz":
		return ruleOpen
	case isGet(r) && r.URL.Path == "/metrics":
		return ruleMetrics
	}
	return ruleSession
}

// apiPath is a route whose answer is data for the page, to be read only from
// the page's own origin. That includes the event stream.
func apiPath(p string) bool { return strings.HasPrefix(p, "/api/") }

// edge is the state of one Handler's edge.
type edge struct {
	host *Host

	mu     sync.Mutex
	cop    *http.CrossOriginProtection
	copKey string
	writes map[[32]byte]*writeWindow
}

type writeWindow struct {
	start time.Time
	count int
}

func newEdge(h *Host) *edge {
	return &edge{host: h, writes: map[[32]byte]*writeWindow{}}
}

// machineNames are the machine's own names, always allowed besides localhost.
var machineNames = sync.OnceValue(func() (names []string) {
	if name, err := os.Hostname(); err == nil {
		name = strings.ToLower(name)
		names = append(names, name)
		if short, _, found := strings.Cut(name, "."); found {
			names = append(names, short)
		}
	}
	return names
})

// alwaysAllowed lists the names a request may use without being on the list.
func alwaysAllowed() []string { return append([]string{"localhost"}, machineNames()...) }

// hostAllowed reports whether the Host the request names is one this server
// answers to: an address, localhost, the machine's own name, or a name the
// owner added. A page on another name that resolves to this address (DNS
// rebinding) sends that other name, and is refused.
func (e *edge) hostAllowed(r *http.Request, a *Auth) bool {
	host := NormalizeHost(r.Host)
	if host == "" {
		return false
	}
	return allowedAnyway(host) || slices.Contains(a.AllowedHosts(), host)
}

// allowedAnyway tells whether a request may use host without its being on the
// list: an address, or one of alwaysAllowed.
func allowedAnyway(host string) bool {
	_, err := netip.ParseAddr(host)
	return err == nil || slices.Contains(alwaysAllowed(), host)
}

// crossOrigin is the cross-origin check with each allowed host trusted, for a
// proxy that rewrites Host. It is made again when the list changes.
func (e *edge) crossOrigin(a *Auth) *http.CrossOriginProtection {
	hosts := a.AllowedHosts()
	key := strings.Join(hosts, ",")
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cop == nil || e.copKey != key {
		c := http.NewCrossOriginProtection()
		for _, host := range hosts {
			if strings.Contains(host, ":") {
				host = "[" + host + "]"
			}
			for _, scheme := range []string{"https://", "http://"} {
				if err := c.AddTrustedOrigin(scheme + host); err != nil {
					log.Debugf("allowed host %q is not trusted as an origin: %v", host, err)
				}
			}
		}
		e.cop, e.copKey = c, key
	}
	return e.cop
}

// allowWrite counts a write of the session and reports whether it is within
// writesPerSecond.
func (e *edge) allowWrite(token string) bool {
	key := hashToken(token)
	now := e.host.Auth().now()
	e.mu.Lock()
	defer e.mu.Unlock()
	w := e.writes[key]
	if w == nil || now.Sub(w.start) >= time.Second {
		if len(e.writes) >= 2*sessionMax {
			for k, old := range e.writes {
				if now.Sub(old.start) >= time.Second {
					delete(e.writes, k)
				}
			}
		}
		w = &writeWindow{start: now}
		e.writes[key] = w
	}
	w.count++
	return w.count <= writesPerSecond
}

// setHeaders puts the headers every answer carries on w.
func setHeaders(w http.ResponseWriter, r *http.Request, a *Auth) {
	h := w.Header()
	h.Set("Content-Security-Policy", contentSecurityPolicy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	if a.Secure(r) {
		h.Set("Strict-Transport-Security", "max-age=31536000")
	}
	if p := r.URL.Path; strings.HasPrefix(p, "/api/") || p == "/login" {
		h.Set("Cache-Control", "no-store")
	}
}

// isJSON reports whether the request says its body is JSON.
func isJSON(r *http.Request) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && media == "application/json"
}

// safeMethod is a method that changes nothing.
func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// edge wraps next in the rules of the edge. Each refusal is answered here, so
// a route sees only a request that passed.
func (h *Host) edge(next http.Handler) http.Handler {
	e := newEdge(h)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := h.Auth()
		setHeaders(w, r, a)

		// 1. Host. Before a password exists the pages, the state and setup answer
		// to any name, so a tunnel's name can be learned at setup. The setup code
		// protects them.
		if !e.hostAllowed(r, a) {
			setupOpen := a.State(r) == StateSetup &&
				(isShell(r) || isGet(r) && r.URL.Path == "/api/session" || r.Method == http.MethodPost && r.URL.Path == "/api/setup")
			if !setupOpen {
				authError(w, http.StatusMisdirectedRequest, "host", map[string]any{"message": "this name is not allowed: add it in Settings, Login and access"})
				return
			}
		}
		// 2. A page of another site may not read the data, whatever cookie the
		// browser holds.
		if apiPath(r.URL.Path) {
			if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
				authError(w, http.StatusForbidden, "cross_origin", nil)
				return
			}
		}
		// 3. Writes come from the page, as JSON.
		if !safeMethod(r.Method) {
			if err := e.crossOrigin(a).Check(r); err != nil {
				authError(w, http.StatusForbidden, "cross_origin", map[string]any{"message": rewrittenHostMessage})
				return
			}
			if !isJSON(r) {
				authError(w, http.StatusUnsupportedMediaType, "json", nil)
				return
			}
		}
		// The gate: a route without a session is closed unless it is named open.
		session := a.SessionValid(r)
		token, _ := a.sessionToken(r)
		switch ruleFor(r) {
		case ruleSession:
			if !session {
				authError(w, http.StatusUnauthorized, "login", nil)
				return
			}
		case ruleOpen, ruleMetrics:
			// The route decides, or it is open.
		}
		// 4. Writes of a session are limited.
		if session && !safeMethod(r.Method) && !e.allowWrite(token) {
			slowDown(w, time.Second)
			return
		}
		// 5. Body caps. The login routes keep a smaller one of their own.
		if r.ContentLength > bodyMax {
			authError(w, http.StatusRequestEntityTooLarge, "too_large", nil)
			return
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, bodyMax)
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, session)))
	})
}

// forwarded reports whether r has a header that a proxy or tunnel adds.
func forwarded(r *http.Request) bool {
	for name := range r.Header {
		switch {
		case strings.HasPrefix(name, "X-Forwarded-"), strings.HasPrefix(name, "Cf-"):
			return true
		case name == "Forwarded", name == "X-Real-Ip", name == "True-Client-Ip", name == "Via":
			return true
		}
	}
	return false
}

// isLocal reports whether r comes from a program on this machine: a loopback
// peer that carries no header a proxy or tunnel adds, so it was not relayed for
// someone else. A local request changes only how the login limiter treats it:
// it has a bucket of its own and is not held by the global failure window. It
// still gets no data and no session (see
// detailAllowed), and its bucket's own limit applies: clientFreeTries wrong
// tries, then one per clientRetryAfter. A reverse proxy on this machine that
// adds no forwarding header, such as a bare nginx proxy_pass, makes every
// visitor local, so all of them share that one bucket.
func isLocal(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	return err == nil && peer.Addr().Unmap().IsLoopback() && !forwarded(r)
}

// bearer is the token of an Authorization: Bearer header, empty when there is none.
func bearer(r *http.Request) string {
	scheme, token, found := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

// detailAllowed reports whether r may be told which sources are down and why a
// run failed: only a session. A request that looks local proves nothing, since
// a reverse proxy on this machine that adds no header makes every visitor one.
func detailAllowed(r *http.Request) bool { return hasSession(r) }

// metricsAllowed reports whether r may read /metrics: a session or the token.
func (h *Host) metricsAllowed(r *http.Request) bool {
	if hasSession(r) {
		return true
	}
	token := bearer(r)
	return token != "" && h.Auth().CheckMetricsToken(token)
}
