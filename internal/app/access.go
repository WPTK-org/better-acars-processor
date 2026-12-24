package app

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"slices"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// errRemovesCurrentHost refuses a change that drops the name its own page uses.
var errRemovesCurrentHost = errors.New("removes the current host")

// accessBodyMax is the largest body of /api/access.
const accessBodyMax = 64 << 10

// accessChange is the body of POST /api/access. A key that is absent is left
// as it is.
type accessChange struct {
	AllowedHosts   *[]string `json:"allowedHosts"`
	TrustedProxies *[]string `json:"trustedProxies"`
	MetricsToken   *string   `json:"metricsToken"`
}

// registerAccess adds the routes that show and change who may reach the server.
// Both need a session.
func (h *Host) registerAccess(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/access", func(w http.ResponseWriter, _ *http.Request) {
		authReply(w, http.StatusOK, h.Auth().accessView())
	})
	mux.HandleFunc("POST /api/access", func(w http.ResponseWriter, r *http.Request) {
		h.Auth().serveAccess(w, r)
	})
}

// accessView is what GET /api/access answers. The metrics token itself is not
// kept, only its hash, so the view says only whether there is one.
func (a *Auth) accessView() map[string]any {
	var token any
	if a.MetricsTokenHash() != nil {
		token = "set"
	}
	return map[string]any{
		"allowedHosts":   a.AllowedHosts(),
		"alwaysAllowed":  alwaysAllowed(),
		"trustedProxies": a.TrustedProxies(),
		"metricsToken":   token,
	}
}

func (a *Auth) serveAccess(w http.ResponseWriter, r *http.Request) {
	var change accessChange
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, accessBodyMax))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		authError(w, http.StatusRequestEntityTooLarge, "too_large", nil)
		return
	}
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err = dec.Decode(&change); err == nil && dec.More() {
			err = errors.New("more than one value")
		}
	}
	if err != nil || change.MetricsToken != nil && *change.MetricsToken != "new" && *change.MetricsToken != "remove" {
		authError(w, http.StatusBadRequest, "bad_json", nil)
		return
	}

	// Everything is checked before anything is stored, so a refused change is not
	// half made.
	var hosts []string
	if change.AllowedHosts != nil {
		var bad string
		var ok bool
		if hosts, bad, ok = cleanHosts(*change.AllowedHosts); !ok {
			authError(w, http.StatusUnprocessableEntity, "bad_host", map[string]any{"value": bad, "message": "that is not a host name"})
			return
		}
	}
	var proxies []netip.Prefix
	if change.TrustedProxies != nil {
		if proxies, err = parseProxies(*change.TrustedProxies); err != nil {
			authError(w, http.StatusUnprocessableEntity, "bad_proxy", map[string]any{"message": err.Error()})
			return
		}
	}
	var token string
	var tokenHash []byte
	if change.MetricsToken != nil && *change.MetricsToken == "new" {
		raw := make([]byte, 32)
		_, _ = rand.Read(raw) // never fails
		token = base64.RawURLEncoding.EncodeToString(raw)
		sum := sha256.Sum256([]byte(token))
		tokenHash = sum[:]
	}

	// The page that sends this came in by a name. Dropping it from the list
	// would lock that page out at once when the name is allowed only by the list.
	// The check reads the list inside the update, so two changes
	// at once cannot both pass it.
	current := NormalizeHost(r.Host)
	// The session this request was let in with, and whether that was over HTTPS as
	// the program saw it then.
	session, signedIn := a.sessionToken(r)
	wasSecure := a.Secure(r)
	err = a.updateChecked(func(f *authFile) error {
		if change.AllowedHosts != nil {
			if current != "" && !allowedAnyway(current) && slices.Contains(f.AllowedHosts, current) && !slices.Contains(hosts, current) {
				return errRemovesCurrentHost
			}
			f.AllowedHosts = hosts
		}
		if change.TrustedProxies != nil {
			f.TrustedProxies = proxyStrings(proxies)
		}
		if change.MetricsToken != nil {
			f.MetricsToken = nil
			if tokenHash != nil {
				f.MetricsToken = &metricsDigest{Hash: tokenHash}
			}
		}
		return nil
	})
	if errors.Is(err, errRemovesCurrentHost) {
		authError(w, http.StatusUnprocessableEntity, "removes_current_host", map[string]any{"host": current, "message": "this page is open on that name"})
		return
	}
	if err != nil {
		log.Error(core.Attention("unable to store the access settings in %s: %v", a.path, err))
		authError(w, http.StatusConflict, "readonly", map[string]any{"reason": "auth.json cannot be written"})
		return
	}
	// Trusting the proxy makes this browser one that came over HTTPS, whose cookie
	// has another name.
	if signedIn && !wasSecure && a.Secure(r) {
		a.setCookie(w, r, session)
	}
	view := a.accessView()
	if token != "" {
		// Shown once: only its hash is kept.
		view["token"] = token
	}
	authReply(w, http.StatusOK, view)
}
