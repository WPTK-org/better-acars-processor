package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"maps"
	"math"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth/signin"
	log "github.com/sirupsen/logrus"
)

// The routes of the AI settings: testing a model of the saved config, and the
// browser sign-ins. No request names an address, a key or a client: those come
// from the config file, and the sign-in services from the program.

const (
	// The time from one connection test of a web session to its next.
	llmTestEvery = 10 * time.Second
	// The longest the exchange of a code, or a sign-out, may take.
	signInExchange = time.Minute
	// The sign-ins that may be waiting for their code at once, in all.
	signInsMax = 8
	// A pasted address holds a code and the scopes, which is more than a login.
	signInBodyMax = 16 << 10
)

// The longest a connection test may take, whatever the block's Timeout says.
var llmTestCap = time.Minute

// llmAPI is what these routes keep between requests.
type llmAPI struct {
	host *Host
	// Held for the length of a connection test: one at a time.
	testing sync.Mutex

	mu sync.Mutex
	// When each web session last started a test.
	tested  map[[sha256.Size]byte]time.Time
	pending map[string]*pendingSignIn
}

// pendingSignIn is a sign-in that waits for its code.
type pendingSignIn struct {
	owner    [sha256.Size]byte // the web session that started it
	provider string
	session  *signin.Session
	expires  time.Time
	busy     bool // its code is being exchanged
}

func (h *Host) registerLLMAPI(mux *http.ServeMux) {
	a := &llmAPI{host: h, tested: map[[sha256.Size]byte]time.Time{}, pending: map[string]*pendingSignIn{}}
	mux.HandleFunc("POST /api/llm/test", a.serveTest)
	mux.HandleFunc("GET /api/llm/signin", a.serveStatus)
	mux.HandleFunc("POST /api/llm/signin/start", a.serveStart)
	mux.HandleFunc("POST /api/llm/signin/finish", a.serveFinish)
	mux.HandleFunc("POST /api/llm/signout", a.serveSignOut)
}

// llmError answers a refusal with its code and a sentence.
func llmError(w http.ResponseWriter, status int, code, message string) {
	authError(w, status, code, map[string]any{"message": message})
}

// writeWithin gives the answer of a slow route longer than the server's usual
// write limit.
func writeWithin(w http.ResponseWriter, d time.Duration) {
	// An error means there is no connection to set, as in a test.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d + httpWriteWait))
}

// webSession names the web session of r, which the edge has found to be live.
func (a *llmAPI) webSession(r *http.Request) [sha256.Size]byte {
	token, _ := a.host.Auth().sessionToken(r)
	return hashToken(token)
}

// loadSaved reads the config file as a start would. problems is what the checks
// say of it; the config is still read as far as it can be.
func loadSaved() (c config.Config, problems, unreadable error) {
	data, err := savedConfig()
	if err != nil {
		return c, nil, err
	}
	loaded, _, problems := config.Parse(data, filepath.Dir(core.ConfigFilePath), config.Options{})
	return loaded.Config, problems, nil
}

// serveTest answers POST /api/llm/test: does the model of one LLM block of the
// saved config answer? A model that does not is a result, not a refusal.
func (a *llmAPI) serveTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Step   int
		Module string
	}
	if !readBody(w, r, &body) {
		return
	}
	kind := map[string]string{"filter": "Filter", "annotate": "Annotate"}[body.Module]
	if kind == "" || body.Step < 1 {
		llmError(w, http.StatusBadRequest, "bad_block", "name a block by its step, from 1, and the module filter or annotate")
		return
	}
	if !a.testing.TryLock() {
		llmError(w, http.StatusConflict, "busy", "another connection test is running: wait for it to end")
		return
	}
	defer a.testing.Unlock()

	c, problems, err := loadSaved()
	switch {
	case err != nil:
		// Nothing of the error: it names a path.
		llmError(w, http.StatusInternalServerError, "config_unreadable", "the config file cannot be read")
		return
	case problems != nil:
		llmError(w, http.StatusUnprocessableEntity, "config_invalid", "the saved config has problems: fix them, then test")
		return
	}
	where := "step " + strconv.Itoa(body.Step) + " " + kind + ".LLM"
	blocks := config.LLMBlocks(c)
	at := slices.IndexFunc(blocks, func(b config.LLMBlock) bool { return b.Where == where })
	if at < 0 {
		llmError(w, http.StatusNotFound, "no_block", "the saved config has no model at "+where)
		return
	}
	if wait := a.reserveTest(a.webSession(r)); wait > 0 {
		seconds := int(math.Ceil(wait.Seconds()))
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		authError(w, http.StatusTooManyRequests, "slow_down", map[string]any{
			"retryAfter": seconds, "message": "wait " + strconv.Itoa(seconds) + " seconds before the next test",
		})
		return
	}
	writeWithin(w, llmTestCap)
	ctx, cancel := context.WithTimeout(r.Context(), llmTestCap)
	defer cancel()
	// No error of a model call or a sign-in repeats a key, a token, a reply's
	// body or its headers, so it can be shown.
	if err := core.TestLLMEndpoint(ctx, blocks[at].Endpoint); err != nil {
		authReply(w, http.StatusOK, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	authReply(w, http.StatusOK, map[string]any{"ok": true})
}

// reserveTest takes the session's next test, or says how long it has to wait.
func (a *llmAPI) reserveTest(owner [sha256.Size]byte) time.Duration {
	now := a.host.Auth().now()
	a.mu.Lock()
	defer a.mu.Unlock()
	for key, at := range a.tested {
		if now.Sub(at) >= llmTestEvery {
			delete(a.tested, key)
		}
	}
	if at, ok := a.tested[owner]; ok {
		return llmTestEvery - now.Sub(at)
	}
	a.tested[owner] = now
	return 0
}

// expireLocked drops the sign-ins whose time is up.
func (a *llmAPI) expireLocked(now time.Time) {
	for id, p := range a.pending {
		if !now.Before(p.expires) {
			delete(a.pending, id)
		}
	}
}

// add keeps p and returns its id. A web session has one sign-in for each
// provider, and when there are signInsMax the oldest goes.
func (a *llmAPI) add(p *pendingSignIn) string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw) // never fails
	id := base64.RawURLEncoding.EncodeToString(raw)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireLocked(a.host.Auth().now())
	for old, other := range a.pending {
		if other.owner == p.owner && other.provider == p.provider {
			delete(a.pending, old)
		}
	}
	for len(a.pending) >= signInsMax {
		oldest := ""
		for old, other := range a.pending {
			if oldest == "" || other.expires.Before(a.pending[oldest].expires) {
				oldest = old
			}
		}
		delete(a.pending, oldest)
	}
	a.pending[id] = p
	return id
}

// pendingView is what the page is told of a sign-in that waits.
func pendingView(id string, p *pendingSignIn) map[string]any {
	view := map[string]any{
		"id": id, "provider": p.provider, "url": p.session.URL,
		"expiresAt": p.expires.UTC().Format(time.RFC3339),
	}
	if p.provider == signin.ChatGPT {
		view["notice"] = chatGPTTerms
	}
	return view
}

// serveStatus answers GET /api/llm/signin: which providers are signed in, and
// the sign-ins of this web session that wait for their code.
func (a *llmAPI) serveStatus(w http.ResponseWriter, r *http.Request) {
	in, err := core.NewSignInManager().SignedIn(r.Context())
	if err != nil {
		llmError(w, http.StatusInternalServerError, "signin_unreadable", err.Error())
		return
	}
	c, _, err := loadSaved()
	var clientErr error
	if err == nil {
		_, _, clientErr = geminiClient(c)
	}
	owner := a.webSession(r)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireLocked(a.host.Auth().now())
	providers := make([]map[string]any, len(signin.Providers))
	for i, provider := range signin.Providers {
		providers[i] = map[string]any{"provider": provider, "signedIn": in[provider], "pending": nil}
		for id, p := range a.pending {
			if p.owner == owner && p.provider == provider {
				providers[i]["pending"] = pendingView(id, p)
			}
		}
		if provider == signin.Gemini {
			providers[i]["clientConfigured"] = err == nil && clientErr == nil
		}
	}
	authReply(w, http.StatusOK, map[string]any{"providers": providers})
}

// readProvider takes the provider a request names, and answers for itself when
// there is no sign-in by that name.
func readProvider(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body struct{ Provider string }
	if !readBody(w, r, &body) {
		return "", false
	}
	if !slices.Contains(signin.Providers, body.Provider) {
		llmError(w, http.StatusBadRequest, "bad_provider", "the provider is openrouter, chatgpt or gemini")
		return "", false
	}
	return body.Provider, true
}

// redirectFor is where the service is told to send the browser. Nothing listens
// there: the person copies the address of the page that does not load.
// openrouter needs none, as its page then shows the code.
func redirectFor(ctx context.Context, provider string) (string, error) {
	if provider == signin.OpenRouter {
		return "", nil
	}
	// For a free port in the form the service takes.
	listener, err := signin.Listen(ctx, provider)
	if err != nil {
		return "", err
	}
	listener.Close()
	return listener.URL, nil
}

func (a *llmAPI) serveStart(w http.ResponseWriter, r *http.Request) {
	provider, ok := readProvider(w, r)
	if !ok {
		return
	}
	request := signin.Request{Provider: provider}
	if provider == signin.Gemini {
		c, _, err := loadSaved()
		if err != nil {
			llmError(w, http.StatusInternalServerError, "config_unreadable", "the config file cannot be read")
			return
		}
		if request.ClientID, request.ClientSecret, err = geminiClient(c); err != nil {
			llmError(w, http.StatusUnprocessableEntity, "no_client", err.Error())
			return
		}
	}
	var err error
	var session *signin.Session
	if request.RedirectURL, err = redirectFor(r.Context(), provider); err == nil {
		session, err = core.NewSignInManager().Start(r.Context(), request)
	}
	if err != nil {
		llmError(w, http.StatusUnprocessableEntity, "signin_failed", err.Error())
		return
	}
	p := &pendingSignIn{
		owner: a.webSession(r), provider: provider, session: session,
		expires: a.host.Auth().now().Add(signInTimeout),
	}
	id := a.add(p)
	authReply(w, http.StatusOK, pendingView(id, p))
}

// claim takes the sign-in id of owner for its exchange. It returns nil if there
// is none, and busy if its code is being exchanged already.
func (a *llmAPI) claim(id string, owner [sha256.Size]byte) (p *pendingSignIn, busy bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireLocked(a.host.Auth().now())
	p = a.pending[id]
	switch {
	case p == nil || p.owner != owner:
		return nil, false
	case p.busy:
		return nil, true
	}
	p.busy = true
	return p, false
}

// release gives the sign-in id back, or with done drops it.
func (a *llmAPI) release(id string, p *pendingSignIn, done bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p.busy = false
	if done {
		delete(a.pending, id)
	}
}

func (a *llmAPI) serveFinish(w http.ResponseWriter, r *http.Request) {
	var body struct{ ID, Input string }
	if !readBodyUpTo(w, r, signInBodyMax, &body) {
		return
	}
	p, busy := a.claim(body.ID, a.webSession(r))
	switch {
	case busy:
		llmError(w, http.StatusConflict, "busy", "that sign-in is being finished")
		return
	case p == nil:
		llmError(w, http.StatusNotFound, "no_signin", "that sign-in has ended: start again")
		return
	}
	// The exchange and the list of models.
	writeWithin(w, 2*signInExchange)
	// A page that goes away must not lose a code that is being spent.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), signInExchange)
	defer cancel()
	err := p.session.Finish(ctx, body.Input)
	again := errors.Is(err, signin.ErrInput)
	a.release(body.ID, p, !again)
	switch {
	case again:
		llmError(w, http.StatusUnprocessableEntity, "bad_input", err.Error()+". Paste it again.")
		return
	case err != nil:
		llmError(w, http.StatusUnprocessableEntity, "signin_failed", err.Error())
		return
	}
	log.Info(core.Content("signed in to %s from the web page", p.provider))
	reply := map[string]any{"provider": p.provider, "signedIn": true}
	if p.provider == signin.ChatGPT {
		models, err := core.NewSignInManager().Models(ctx)
		if err != nil {
			reply["message"] = "signed in, but the account's models could not be listed: " + err.Error()
		} else {
			list := make([]map[string]string, len(models))
			for i, model := range models {
				list[i] = map[string]string{"slug": core.CleanReply(model.Slug, 100, false), "name": core.CleanReply(model.Name, 100, false)}
			}
			reply["models"] = list
		}
	}
	authReply(w, http.StatusOK, reply)
}

// drop ends the sign-ins to provider that wait, so that none undoes a sign-out.
// It reports false, and drops nothing, while a code is being exchanged.
func (a *llmAPI) drop(provider string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.pending {
		if p.provider == provider && p.busy {
			return false
		}
	}
	maps.DeleteFunc(a.pending, func(_ string, p *pendingSignIn) bool { return p.provider == provider })
	return true
}

func (a *llmAPI) serveSignOut(w http.ResponseWriter, r *http.Request) {
	provider, ok := readProvider(w, r)
	if !ok {
		return
	}
	if !a.drop(provider) {
		llmError(w, http.StatusConflict, "busy", "a sign-in to that provider is being finished: sign out when it has ended")
		return
	}
	writeWithin(w, signInExchange)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), signInExchange)
	defer cancel()
	note, err := core.NewSignInManager().SignOut(ctx, provider)
	if err != nil {
		llmError(w, http.StatusInternalServerError, "signout_failed", err.Error())
		return
	}
	authReply(w, http.StatusOK, map[string]any{"message": note})
}
