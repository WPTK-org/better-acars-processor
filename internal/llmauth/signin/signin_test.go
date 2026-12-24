package signin_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth/signin"
)

// fake is every sign-in service at once, with made-up tokens.
type fake struct {
	*httptest.Server
	key *rsa.PrivateKey

	lock sync.Mutex
	// What was sent to each path, forms and JSON alike.
	got map[string][]url.Values
	// Changes what the next ID token claims.
	claims func(map[string]any)
	// The address the sign-in was started with.
	nonce, challenge string
	scope            string
	refreshScope     string
	refreshError     string
	refreshes        int
	revokeStatus     int
}

const planScope = "openid offline_access chatgpt.tokens.use.direct"

func newFake(t *testing.T) *fake {
	t.Helper()
	f := newFakeAt(t, httptest.NewServer)
	t.Cleanup(f.Close)
	return f
}

// newBubbleFake is newFake without a network, for a testutil.Bubble.
func newBubbleFake(t *testing.T) *fake {
	t.Helper()
	f := newFakeAt(t, func(h http.Handler) *httptest.Server { return httptest.NewTestServer(t, h) })
	// Starts it, which gives it its URL.
	f.Client()
	return f
}

func newFakeAt(t *testing.T, start func(http.Handler) *httptest.Server) *fake {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fake{key: key, got: map[string][]url.Values{}, scope: planScope, revokeStatus: http.StatusOK}
	f.Server = start(http.HandlerFunc(f.serve))
	return f
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	f.lock.Lock()
	defer f.lock.Unlock()
	raw, _ := io.ReadAll(r.Body)
	v, _ := url.ParseQuery(string(raw))
	var object map[string]string
	if json.Unmarshal(raw, &object) == nil {
		v = url.Values{}
		for k, s := range object {
			v.Set(k, s)
		}
	}
	f.got[r.URL.Path] = append(f.got[r.URL.Path], v)
	reply := func(a any) { _ = json.NewEncoder(w).Encode(a) }
	if verifier := v.Get("code_verifier"); verifier != "" {
		sum := sha256.Sum256([]byte(verifier))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge {
			w.WriteHeader(http.StatusForbidden)
			return
		}
	}
	switch r.URL.Path {
	case "/openrouter/keys":
		reply(map[string]string{"key": "sk-or-made-up"})
	case "/discovery":
		reply(map[string]string{"jwks_uri": f.URL + "/jwks", "revocation_endpoint": f.URL + "/revoke"})
	case "/jwks":
		reply(map[string]any{"keys": []any{map[string]string{
			"kty": "RSA", "kid": "1", "n": base64.RawURLEncoding.EncodeToString(f.key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(f.key.E)).Bytes()),
		}}})
	case "/token":
		if v.Get("grant_type") == "refresh_token" {
			if f.refreshError != "" {
				w.WriteHeader(http.StatusBadRequest)
				reply(map[string]any{"error": map[string]string{"code": f.refreshError, "message": "SECRET words"}})
				return
			}
			f.refreshes++
			n := string(rune('0' + f.refreshes))
			reply(map[string]any{
				"access_token": "access-" + n, "refresh_token": "refresh-" + n, "expires_in": 3600, "scope": f.refreshScope,
			})
			return
		}
		claims := map[string]any{
			"iss": f.URL, "aud": "oaiapp_made-up", "sub": "person-1", "email": "a@example.com",
			"exp": 4102444800, "nonce": f.nonce,
		}
		if f.claims != nil {
			f.claims(claims)
		}
		reply(map[string]any{
			// Runs out at once, so the next use renews it.
			"access_token": "access-0", "refresh_token": "refresh-0", "expires_in": 60,
			"scope": f.scope, "id_token": f.sign(claims),
		})
	case "/revoke":
		w.WriteHeader(f.revokeStatus)
	case "/models":
		reply(map[string]any{"models": []any{
			map[string]string{"slug": "shown", "display_name": "Shown", "visibility": "list"},
			map[string]string{"slug": "hidden", "visibility": "hide"},
		}})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fake) sign(claims map[string]any) string {
	encode := func(a any) string {
		b, _ := json.Marshal(a)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	signed := encode(map[string]string{"alg": "RS256", "kid": "1"}) + "." + encode(claims)
	digest := sha256.Sum256([]byte(signed))
	signature, _ := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, digest[:])
	return signed + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func (f *fake) sent(path string) []url.Values {
	f.lock.Lock()
	defer f.lock.Unlock()
	return f.got[path]
}

func (f *fake) manager(path string) *signin.Manager {
	return &signin.Manager{
		Path: path, Write: core.WriteAtomic, HTTP: f.Client(), Name: "made-up-app", SaveRetry: 200 * time.Millisecond,
		Endpoints: signin.Endpoints{
			OpenRouterAuthorize: f.URL + "/openrouter/auth", OpenRouterKeys: f.URL + "/openrouter/keys",
			ChatGPTAuthorize: f.URL + "/authorize", ChatGPTToken: f.URL + "/token", ChatGPTIssuer: f.URL,
			ChatGPTDiscovery: f.URL + "/discovery", ChatGPTModels: f.URL + "/models",
			GoogleAuthorize: f.URL + "/google/auth", GoogleToken: f.URL + "/token", GoogleRevoke: f.URL + "/revoke",
		},
	}
}

// start begins a sign-in and notes what the service would have been told.
func (f *fake) start(t *testing.T, m *signin.Manager, r signin.Request) (*signin.Session, url.Values) {
	t.Helper()
	s, err := m.Start(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	f.lock.Lock()
	defer f.lock.Unlock()
	f.nonce, f.challenge = q.Get("nonce"), q.Get("code_challenge")
	if q.Get("code_challenge_method") != "S256" || f.challenge == "" {
		t.Errorf("no PKCE in %s", s.URL)
	}
	return s, q
}

const redirect = "http://127.0.0.1:1234/auth/callback"

func callback(q url.Values, more string) string {
	return redirect + "?code=made-up-code&state=" + q.Get("state") + more
}

func signInChatGPT(t *testing.T, f *fake, m *signin.Manager) {
	t.Helper()
	s, q := f.start(t, m, signin.Request{Provider: signin.ChatGPT, RedirectURL: redirect})
	if err := s.Finish(t.Context(), callback(q, "&client_id=oaiapp_made-up")); err != nil {
		t.Fatal(err)
	}
}

func stored(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestOpenRouter(t *testing.T) {
	f := newFake(t)
	path := filepath.Join(t.TempDir(), "signin.json")
	m := f.manager(path)
	source := m.Source(signin.OpenRouter, "", "")
	if _, err := source.Token(t.Context()); err == nil || !strings.Contains(err.Error(), "-llm-signin openrouter") {
		t.Errorf("before signing in: %v", err)
	}

	l, err := signin.Listen(t.Context(), signin.OpenRouter)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	s, q := f.start(t, m, signin.Request{Provider: signin.OpenRouter, RedirectURL: l.URL})
	if q.Get("callback_url") != l.URL || !strings.HasPrefix(l.URL, "http://localhost:") || strings.Contains(s.CodeURL, "callback_url") {
		t.Errorf("%s and %s", s.URL, s.CodeURL)
	}
	got := l.Wait(s)
	// The test's client may try ::1 first for localhost.
	at := strings.Replace(l.URL, "localhost", "127.0.0.1", 1)
	for query, status := range map[string]int{"?code=other&state=wrong": 400, "?code=made-up-code&state=" + q.Get("state"): 200} {
		resp, err := f.Client().Get(at + query)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != status {
			t.Errorf("%s: %d", query, resp.StatusCode)
		}
	}
	if err := s.Finish(t.Context(), <-got); err != nil {
		t.Fatal(err)
	}
	if key, err := source.Token(t.Context()); key != "sk-or-made-up" || err != nil {
		t.Errorf("%q %v", key, err)
	}
	note, err := m.SignOut(t.Context(), signin.OpenRouter)
	if err != nil || !strings.Contains(note, "openrouter.ai/settings/keys") || strings.Contains(stored(t, path), "sk-or") {
		t.Errorf("%q %v", note, err)
	}

	// A code pasted alone, from the page that shows it.
	s, _ = f.start(t, m, signin.Request{Provider: signin.OpenRouter})
	if err := s.Finish(t.Context(), "  made-up-code\n"); err != nil {
		t.Error(err)
	}
}

// OpenRouter sends no state back when the person refuses. The page says so. The
// program waits on, as any page can make the browser send that request.
func TestOpenRouterRefused(t *testing.T) {
	f := newFake(t)
	m := f.manager(filepath.Join(t.TempDir(), "signin.json"))
	l, err := signin.Listen(t.Context(), signin.OpenRouter)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	s, q := f.start(t, m, signin.Request{Provider: signin.OpenRouter, RedirectURL: l.URL})
	got := l.Wait(s)
	at := strings.Replace(l.URL, "localhost", "127.0.0.1", 1)
	page := func(query string) string {
		t.Helper()
		resp, err := f.Client().Get(at + query)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		text, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	for query, refused := range map[string]bool{
		"?error=access_denied":             true,
		"":                                 true,
		"?error=access_denied&state=wrong": false,
		"?code=made-up-code":               false,
	} {
		if text := page(query); strings.Contains(text, "refused") != refused || strings.Contains(text, "access_denied") {
			t.Errorf("%q: %s", query, text)
		}
	}
	// The same sign-in can still be allowed.
	page("?code=made-up-code&state=" + q.Get("state"))
	if input := <-got; !strings.Contains(input, "made-up-code") {
		t.Errorf("the program was told %q", input)
	}
	// Pasted, it comes from the person.
	if err := s.Finish(t.Context(), l.URL+"?error=access_denied"); err == nil || errors.Is(err, signin.ErrInput) || !strings.Contains(err.Error(), "access_denied") {
		t.Errorf("pasted: %v", err)
	}
}

// Only OpenRouter leaves the state out when the person refuses. A bare visit
// during another sign-in is no refusal.
func TestBareVisitIsNoRefusal(t *testing.T) {
	f := newFake(t)
	m := f.manager(filepath.Join(t.TempDir(), "signin.json"))
	l, err := signin.Listen(t.Context(), signin.Gemini)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	s, _ := f.start(t, m, signin.Request{Provider: signin.Gemini, RedirectURL: l.URL, ClientID: "made-up-client", ClientSecret: "made-up-secret"})
	l.Wait(s)
	resp, err := f.Client().Get(l.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	text, err := io.ReadAll(resp.Body)
	if err != nil || strings.Contains(string(text), "refused") {
		t.Errorf("%s, %v", text, err)
	}
}

func TestPastedInput(t *testing.T) {
	f := newFake(t)
	m := f.manager(filepath.Join(t.TempDir(), "signin.json"))
	s, q := f.start(t, m, signin.Request{Provider: signin.ChatGPT, RedirectURL: redirect})
	for name, input := range map[string]string{
		"nothing":                      "",
		"words":                        "no thank you",
		"a bare code":                  "made-up-code",
		"another state":                redirect + "?code=made-up-code&state=other",
		"no state":                     redirect + "?code=made-up-code",
		"a refusal of another sign-in": redirect + "?error=access_denied&state=other",
		"no code at all":               redirect + "?state=" + q.Get("state"),
	} {
		if err := s.Finish(t.Context(), input); !errors.Is(err, signin.ErrInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	err := s.Finish(t.Context(), redirect+"?error=access_denied&state="+q.Get("state"))
	if err == nil || errors.Is(err, signin.ErrInput) || !strings.Contains(err.Error(), "access_denied") {
		t.Errorf("refused: %v", err)
	}
	if len(f.sent("/token")) != 0 {
		t.Error("a code was exchanged")
	}
}

func TestChatGPTSignIn(t *testing.T) {
	f := newFake(t)
	path := filepath.Join(t.TempDir(), "signin.json")
	m := f.manager(path)
	_, q := f.start(t, m, signin.Request{Provider: signin.ChatGPT, RedirectURL: redirect})
	host := q.Get("ext_agent_host_id")
	if q.Get("client_id") != "dynamic_agent_client" || q.Get("agent_name_hint") != "made-up-app" ||
		!strings.HasPrefix(host, "urn:uuid:") || q.Get("resource") != "https://api.openai.com/v1" ||
		q.Get("scope") != "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct" {
		t.Errorf("first sign-in: %v", q)
	}
	signInChatGPT(t, f, m)
	if sent := f.sent("/token")[0]; sent.Get("client_id") != "oaiapp_made-up" || sent.Get("redirect_uri") != redirect || sent.Has("client_secret") {
		t.Errorf("exchange: %v", sent)
	}
	if info, err := os.Stat(path); err != nil || os.PathSeparator == '/' && info.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", info.Mode(), err)
	}

	// Signing in again keeps the registration and the host.
	_, q = f.start(t, m, signin.Request{Provider: signin.ChatGPT, RedirectURL: redirect})
	if q.Get("client_id") != "oaiapp_made-up" || q.Has("agent_name_hint") || q.Get("ext_agent_host_id") != host ||
		q.Get("login_hint") != "a@example.com" || q.Has("id_token_hint") {
		t.Errorf("second sign-in: %v", q)
	}
	models, err := m.Models(t.Context())
	if err != nil || len(models) != 1 || models[0].Slug != "shown" {
		t.Errorf("%v %v", models, err)
	}
}

func TestChatGPTRefused(t *testing.T) {
	for name, change := range map[string]func(*fake){
		"no plan scope": func(f *fake) { f.scope = "openid offline_access" },
		"another nonce": func(f *fake) { f.claims = func(c map[string]any) { c["nonce"] = "other" } },
		"another aud":   func(f *fake) { f.claims = func(c map[string]any) { c["aud"] = "other" } },
		"another iss":   func(f *fake) { f.claims = func(c map[string]any) { c["iss"] = "other" } },
		"expired":       func(f *fake) { f.claims = func(c map[string]any) { c["exp"] = 1 } },
		"another key": func(f *fake) {
			f.claims = func(map[string]any) { f.key, _ = rsa.GenerateKey(rand.Reader, 2048) }
			// The set of keys is read after the token is signed, so sign with a
			// key that is then replaced.
			original := f.key
			f.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/jwks" {
					f.lock.Lock()
					f.key = original
					f.lock.Unlock()
				}
				f.serve(w, r)
			})
		},
	} {
		f := newFake(t)
		change(f)
		path := filepath.Join(t.TempDir(), "signin.json")
		s, q := f.start(t, f.manager(path), signin.Request{Provider: signin.ChatGPT, RedirectURL: redirect})
		if err := s.Finish(t.Context(), callback(q, "&client_id=oaiapp_made-up")); err == nil {
			t.Errorf("%s: signed in", name)
		}
		if strings.Contains(stored(t, path), "access-0") {
			t.Errorf("%s: the tokens were saved", name)
		}
	}
	f := newFake(t)
	s, q := f.start(t, f.manager(filepath.Join(t.TempDir(), "signin.json")), signin.Request{Provider: signin.ChatGPT, RedirectURL: redirect})
	if err := s.Finish(t.Context(), callback(q, "")); err == nil || len(f.sent("/token")) != 0 {
		t.Errorf("no client ID: %v", err)
	}
}

// Two programs, or a program before and after a restart, share one file. The
// refresh token changes with each use, so it must be used once.
func TestRefreshIsSharedAndKept(t *testing.T) {
	f := newFake(t)
	path := filepath.Join(t.TempDir(), "signin.json")
	signInChatGPT(t, f, f.manager(path))

	var wg sync.WaitGroup
	for range 8 {
		source := f.manager(path).Source(signin.ChatGPT, "", "")
		wg.Go(func() {
			if token, err := source.Token(context.Background()); token != "access-1" || err != nil {
				t.Errorf("%q %v", token, err)
			}
		})
	}
	wg.Wait()
	if f.refreshes != 1 {
		t.Fatalf("%d refreshes", f.refreshes)
	}
	if sent := f.sent("/token")[1]; sent.Get("refresh_token") != "refresh-0" || sent.Get("client_id") != "oaiapp_made-up" || sent.Has("scope") {
		t.Errorf("refresh: %v", sent)
	}

	// A token the service refuses is renewed with the newest refresh token.
	source := f.manager(path).Source(signin.ChatGPT, "", "")
	for _, want := range []string{"access-1", "access-2"} {
		if token, err := source.Token(t.Context()); token != want || err != nil {
			t.Errorf("%q %v, want %q", token, err, want)
		}
		source.Invalidate(want)
	}
	if last := f.sent("/token")[2]; last.Get("refresh_token") != "refresh-1" {
		t.Errorf("refresh: %v", last)
	}
}

func TestSpentRefreshTokenIsCleared(t *testing.T) {
	f := newFake(t)
	path := filepath.Join(t.TempDir(), "signin.json")
	signInChatGPT(t, f, f.manager(path))

	f.refreshError = "server_busy"
	if _, err := f.manager(path).Source(signin.ChatGPT, "", "").Token(t.Context()); err == nil || !strings.Contains(stored(t, path), "refresh-0") {
		t.Errorf("a passing error: %v", err)
	}
	f.refreshError = "refresh_token_reused"
	_, err := f.manager(path).Source(signin.ChatGPT, "", "").Token(t.Context())
	if err == nil || !strings.Contains(err.Error(), "refresh_token_reused") || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("%v", err)
	}
	if s := stored(t, path); strings.Contains(s, "refresh-0") || !strings.Contains(s, "oaiapp_made-up") {
		t.Errorf("kept: %s", s)
	}
}

func TestUnwritableFileSparesTheRefreshToken(t *testing.T) {
	f := newFake(t)
	path := filepath.Join(t.TempDir(), "signin.json")
	signInChatGPT(t, f, f.manager(path))
	m := f.manager(path)
	m.Write = func(string, []byte) error { return errors.New("read-only") }
	if _, err := m.Source(signin.ChatGPT, "", "").Token(t.Context()); err == nil || f.refreshes != 0 {
		t.Errorf("%v, %d refreshes", err, f.refreshes)
	}
}

func TestChatGPTSignOut(t *testing.T) {
	f := newFake(t)
	path := filepath.Join(t.TempDir(), "signin.json")
	m := f.manager(path)
	signInChatGPT(t, f, m)
	note, err := m.SignOut(t.Context(), signin.ChatGPT)
	if err != nil || note != "Signed out." {
		t.Errorf("%q %v", note, err)
	}
	if sent := f.sent("/revoke")[0]; sent.Get("token") != "refresh-0" || sent.Get("client_id") != "oaiapp_made-up" || sent.Get("token_type_hint") != "refresh_token" {
		t.Errorf("revoke: %v", sent)
	}
	if s := stored(t, path); strings.Contains(s, "refresh-0") || strings.Contains(s, "access-0") || !strings.Contains(s, "oaiapp_made-up") {
		t.Errorf("kept: %s", s)
	}
	if note, _ := m.SignOut(t.Context(), signin.ChatGPT); !strings.Contains(note, "forgotten") || strings.Contains(stored(t, path), "oaiapp") {
		t.Errorf("%q", note)
	}

	// Cleared even when the service does not confirm it.
	signInChatGPT(t, f, m)
	f.revokeStatus = http.StatusBadRequest
	note, err = m.SignOut(t.Context(), signin.ChatGPT)
	if err != nil || !strings.Contains(note, "did not confirm") || strings.Contains(stored(t, path), "refresh-0") {
		t.Errorf("%q %v", note, err)
	}
}

func TestGemini(t *testing.T) {
	f := newFake(t)
	path := filepath.Join(t.TempDir(), "signin.json")
	m := f.manager(path)
	f.scope = "https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/generative-language.retriever"
	if _, err := m.Start(t.Context(), signin.Request{Provider: signin.Gemini, RedirectURL: redirect}); err == nil {
		t.Error("started without a client")
	}
	r := signin.Request{Provider: signin.Gemini, RedirectURL: redirect, ClientID: "made-up-client", ClientSecret: "made-up-secret"}
	s, q := f.start(t, m, r)
	if q.Get("client_id") != "made-up-client" || q.Get("access_type") != "offline" || strings.Contains(s.URL, "made-up-secret") {
		t.Errorf("%s", s.URL)
	}
	if err := s.Finish(t.Context(), callback(q, "")); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored(t, path), "made-up-secret") {
		t.Error("the client secret was saved")
	}
	raw, err := m.AuthorizedUser(t.Context(), r.ClientID, r.ClientSecret)
	var credentials map[string]string
	if err != nil || json.Unmarshal(raw, &credentials) != nil || credentials["type"] != "authorized_user" || credentials["refresh_token"] != "refresh-0" {
		t.Errorf("%v %v", credentials, err)
	}
	token, err := m.Source(signin.Gemini, r.ClientID, r.ClientSecret).Token(t.Context())
	if token != "access-1" || err != nil {
		t.Errorf("%q %v", token, err)
	}
	if sent := f.sent("/token")[1]; sent.Get("client_secret") != "made-up-secret" || sent.Has("resource") {
		t.Errorf("refresh: %v", sent)
	}
	if _, err := m.Source(signin.Gemini, "another-client", "x").Token(t.Context()); err == nil {
		t.Error("a token for another client")
	}

	// A permission unticked.
	f.scope = "https://www.googleapis.com/auth/cloud-platform"
	s, q = f.start(t, m, r)
	if err := s.Finish(t.Context(), callback(q, "")); err == nil {
		t.Error("signed in without a permission")
	}
}
