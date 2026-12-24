// Package signin signs a person in to a language model service in a browser
// (OAuth with PKCE), keeps what comes back in one private file, and renews it.
// The command line drives it, and a web page can: Start gives the address to
// open, and Finish takes what the browser was sent back with.
//
// No error of it repeats a token, a key, a code or a reply's body.
package signin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The services one can sign in to.
const (
	OpenRouter = "openrouter"
	ChatGPT    = "chatgpt"
	Gemini     = "gemini"
)

// Providers is every one of them.
var Providers = []string{OpenRouter, ChatGPT, Gemini}

// The largest reply read from a sign-in service.
const replyLimit = 256 << 10

// Endpoints are the services' addresses. Tests replace them.
type Endpoints struct {
	OpenRouterAuthorize, OpenRouterKeys string
	// The rest of OpenAI's addresses are read from ChatGPTDiscovery.
	ChatGPTAuthorize, ChatGPTToken, ChatGPTIssuer, ChatGPTDiscovery, ChatGPTModels string
	GoogleAuthorize, GoogleToken, GoogleRevoke                                     string
}

// Public is the services themselves.
func Public() Endpoints {
	return Endpoints{ //nolint:gosec // addresses
		OpenRouterAuthorize: "https://openrouter.ai/auth",
		OpenRouterKeys:      "https://openrouter.ai/api/v1/auth/keys",
		ChatGPTAuthorize:    "https://auth.openai.com/api/accounts/authorize",
		ChatGPTToken:        "https://auth.openai.com/api/accounts/oauth/token",
		ChatGPTIssuer:       "https://auth.openai.com",
		ChatGPTDiscovery:    "https://auth.openai.com/.well-known/openid-configuration",
		ChatGPTModels:       "https://api.openai.com/v1/models",
		GoogleAuthorize:     "https://accounts.google.com/o/oauth2/v2/auth",
		GoogleToken:         "https://oauth2.googleapis.com/token",
		GoogleRevoke:        "https://oauth2.googleapis.com/revoke",
	}
}

// Manager signs in, out and renews.
type Manager struct {
	// Path is the file the tokens are kept in.
	Path string
	// Write replaces a file in one step, readable by its owner alone.
	Write func(path string, data []byte) error
	// Restrict makes the lock file its owner's alone, where opening it with
	// mode 0600 does not. It may be nil.
	Restrict func(path string) error
	// SaveRetry is how long a failed write is tried again, 0 for 5 seconds.
	SaveRetry time.Duration
	// ResaveEvery is how often a token that could not be written is tried
	// again, 0 for 30 seconds.
	ResaveEvery time.Duration
	// Warn tells the person something to act on. It holds no secret. It may be
	// nil.
	Warn func(message string)
	// HTTP calls the services. It must not follow redirects.
	HTTP      *http.Client
	Endpoints Endpoints
	// The name shown to the person where the service takes one.
	Name string
}

// Request is what to sign in to.
type Request struct {
	Provider string
	// RedirectURL is where the browser is sent back to, on this machine.
	// openrouter may leave it empty: its page then shows a code.
	RedirectURL string
	// The person's own OAuth client, for gemini.
	ClientID, ClientSecret string
}

// Session is one sign-in in progress. It works once.
type Session struct {
	// URL is the address to open in a browser.
	URL string
	// CodeURL, where there is one, shows a code instead of sending the browser
	// back, for a browser that cannot reach this machine.
	CodeURL string

	m                      *Manager
	request                Request
	state, nonce, verifier string
	// The client ID kept from an earlier sign-in to chatgpt.
	clientID string
}

// ErrInput is something pasted that cannot be read. The session is still good.
var ErrInput = errors.New("that is not the address the browser was sent to, nor a code")

// random is n random bytes in base64url.
func random(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails
	return base64.RawURLEncoding.EncodeToString(b)
}

// challenge is the S256 code challenge of a PKCE verifier.
func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Start begins a sign-in. It writes the token file, to find out now that it can,
// and calls no service.
func (m *Manager) Start(ctx context.Context, r Request) (*Session, error) {
	s := &Session{m: m, request: r, state: random(32), nonce: random(32), verifier: random(48)}
	switch {
	case !slices.Contains(Providers, r.Provider):
		return nil, errors.New("there is no sign-in for that name")
	case r.RedirectURL == "" && r.Provider != OpenRouter:
		return nil, errors.New("a redirect address is needed")
	case r.Provider == Gemini && (r.ClientID == "" || r.ClientSecret == ""):
		return nil, errors.New("gemini needs the ClientID and ClientSecret of your own OAuth client")
	}
	// A sign-in that cannot be kept must be found out before it is made.
	var hostID, email string
	err := m.update(ctx, func(f *file) (bool, error) {
		if r.Provider == ChatGPT {
			if f.HostID == "" {
				f.HostID = newHostID()
			}
			hostID = f.HostID
			if f.ChatGPT != nil {
				s.clientID, email = f.ChatGPT.ClientID, f.ChatGPT.Email
			}
		}
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	address := func(base string, q url.Values) string {
		q.Set("code_challenge", challenge(s.verifier))
		q.Set("code_challenge_method", "S256")
		return base + "?" + q.Encode()
	}
	switch r.Provider {
	case OpenRouter:
		s.CodeURL = address(m.Endpoints.OpenRouterAuthorize, url.Values{"key_label": {m.Name}})
		s.URL = s.CodeURL
		if r.RedirectURL != "" {
			s.URL = address(m.Endpoints.OpenRouterAuthorize, url.Values{
				"callback_url": {r.RedirectURL}, "state": {s.state}, "key_label": {m.Name},
			})
		}
	case ChatGPT:
		q := url.Values{
			"response_type": {"code"}, "redirect_uri": {r.RedirectURL}, "scope": {chatGPTScopes},
			"resource": {chatGPTResource}, "state": {s.state}, "nonce": {s.nonce}, "ext_agent_host_id": {hostID},
		}
		if s.clientID == "" {
			q.Set("client_id", chatGPTRegister)
			q.Set("agent_name_hint", m.Name)
		} else {
			q.Set("client_id", s.clientID)
			// The ID token is not sent as a hint: the address is shown.
			if email != "" {
				q.Set("login_hint", email)
			}
		}
		s.URL = address(m.Endpoints.ChatGPTAuthorize, q)
	case Gemini:
		s.URL = address(m.Endpoints.GoogleAuthorize, url.Values{
			"client_id": {r.ClientID}, "redirect_uri": {r.RedirectURL}, "response_type": {"code"},
			"scope": {strings.Join(googleScopes, " ")}, "state": {s.state},
			// Both, so that a refresh token is given every time.
			"access_type": {"offline"}, "prompt": {"consent"},
		})
	}
	return s, nil
}

var plainCode = regexp.MustCompile(`^[A-Za-z0-9._~/+=-]{8,1000}$`)

// read takes the code, and the other values of the callback, from what was
// pasted: the whole address, its query, or for openrouter and gemini the code
// alone.
func (s *Session) read(input string) (url.Values, error) {
	input = strings.TrimSpace(input)
	var query string
	switch {
	case strings.HasPrefix(input, "http://") || strings.HasPrefix(input, "https://"):
		u, err := url.Parse(input)
		if err != nil {
			return nil, ErrInput
		}
		query = u.RawQuery
	case strings.Contains(input, "code=") || strings.Contains(input, "error="):
		query = strings.TrimPrefix(input, "?")
	case s.request.Provider != ChatGPT && plainCode.MatchString(input):
		// PKCE ties the code to this session.
		return url.Values{"code": {input}}, nil
	default:
		return nil, ErrInput
	}
	v, err := url.ParseQuery(query)
	if err != nil {
		return nil, ErrInput
	}
	refusal := v.Get("error")
	// OpenRouter sends no state when the person refuses.
	if v.Get("state") != s.state && (refusal == "" || v.Has("state")) {
		return nil, fmt.Errorf("%w: it belongs to another sign-in", ErrInput)
	}
	if refusal != "" {
		return nil, fmt.Errorf("the sign-in was refused (%s)", safeCode(refusal))
	}
	if v.Get("code") == "" {
		return nil, ErrInput
	}
	return v, nil
}

// Finish exchanges the code in input for a key or tokens and saves them.
func (s *Session) Finish(ctx context.Context, input string) error {
	v, err := s.read(input)
	if err != nil {
		return err
	}
	switch s.request.Provider {
	case OpenRouter:
		return s.finishOpenRouter(ctx, v.Get("code"))
	case ChatGPT:
		return s.finishChatGPT(ctx, v.Get("code"), v.Get("client_id"))
	default:
		return s.finishGoogle(ctx, v.Get("code"))
	}
}

var codeWord = regexp.MustCompile(`^[a-z0-9_]{1,80}$`)

// safeCode is an error code of a service, or nothing that could hold a secret.
func safeCode(code string) string {
	if codeWord.MatchString(code) {
		return code
	}
	return "unknown error"
}

// serviceError is a refusal by a sign-in service: its status and error code,
// never its words.
type serviceError struct {
	status int
	code   string
}

func (e serviceError) Error() string {
	if e.code == "" {
		return fmt.Sprintf("the sign-in service answered %d", e.status)
	}
	return fmt.Sprintf("the sign-in service answered %d (%s)", e.status, e.code)
}

// do sends a request and reads the JSON reply into out, which may be nil.
func (m *Manager) do(req *http.Request, out any) error {
	resp, err := m.HTTP.Do(req)
	if err != nil {
		var urlError *url.Error
		if errors.As(err, &urlError) {
			err = urlError.Err
		}
		return fmt.Errorf("cannot reach %s: %w", req.URL.Host, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, replyLimit+1))
	if err != nil || len(raw) > replyLimit {
		return errors.New("the sign-in service's reply cannot be read")
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return serviceError{resp.StatusCode, errorCode(raw)}
	}
	if out != nil && json.Unmarshal(raw, out) != nil {
		return errors.New("the sign-in service's reply is not what was expected")
	}
	return nil
}

// errorCode reads "error": "code" or "error": {"code": "code"}.
func errorCode(raw []byte) string {
	var reply struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &reply) != nil {
		return ""
	}
	var code string
	if json.Unmarshal(reply.Error, &code) != nil {
		var object struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(reply.Error, &object)
		code = object.Code
	}
	if !codeWord.MatchString(code) {
		return ""
	}
	return code
}

func (m *Manager) get(ctx context.Context, address, bearer string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return errors.New("bad sign-in address")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	return m.do(req, out)
}

func (m *Manager) post(ctx context.Context, address, contentType, body string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(body))
	if err != nil {
		return errors.New("bad sign-in address")
	}
	req.Header.Set("Content-Type", contentType)
	return m.do(req, out)
}

func (m *Manager) form(ctx context.Context, address string, v url.Values, out any) error {
	return m.post(ctx, address, "application/x-www-form-urlencoded", v.Encode(), out)
}

// tokenReply is what a token endpoint answers.
type tokenReply struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Scope        string `json:"scope"`
}

func (r tokenReply) expiry() time.Time {
	life := time.Duration(r.ExpiresIn) * time.Second
	if life <= 0 || life > 24*time.Hour {
		life = time.Hour
	}
	return time.Now().Add(life)
}
