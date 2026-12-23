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
	// When each web session last started a test, and last listed models.
	tested, listed map[[sha256.Size]byte]time.Time
	pending        map[string]*pendingSignIn
	// The providers being signed out of.
	signingOut map[string]bool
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
	a := &llmAPI{
		host: h, pending: map[string]*pendingSignIn{}, signingOut: map[string]bool{},
		tested: map[[sha256.Size]byte]time.Time{}, listed: map[[sha256.Size]byte]time.Time{},
	}
	// Each of these may renew or be given a token, which a stop has to wait for.
	mux.HandleFunc("POST /api/llm/test", a.waitedFor(a.serveTest))
	mux.HandleFunc("GET /api/llm/signin", a.waitedFor(a.serveStatus))
	mux.HandleFunc("GET /api/llm/signin/models", a.waitedFor(a.serveModels))
	mux.HandleFunc("POST /api/llm/signin/start", a.waitedFor(a.serveStart))
	mux.HandleFunc("POST /api/llm/signin/finish", a.waitedFor(a.serveFinish))
	mux.HandleFunc("POST /api/llm/signout", a.waitedFor(a.serveSignOut))
}

// The longest Close waits for the requests that hold a token: an exchange, and
// a renewal it may set off.
const tokenWait = signInExchange + signin.RenewalTime

// waitedFor makes Close wait for serve, and refuses it once Close has begun.
func (a *llmAPI) waitedFor(serve http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h := a.host
		h.mu.Lock()
		closing := h.closing
		if !closing {
			h.tokens.Add(1)
		}
		h.mu.Unlock()
		if closing {
			llmError(w, http.StatusServiceUnavailable, "stopping", "the program is stopping")
			return
		}
		defer h.tokens.Done()
		serve(w, r)
	}
}

// waitForTokens returns when the requests that hold a token have ended, so that
// a token that replaced a spent one is on disk before the program ends.
func (h *Host) waitForTokens() {
	h.mu.Lock()
	h.closing = true
	h.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.tokens.Wait()
	}()
	select {
	case <-done:
	case <-time.After(tokenWait):
		log.Warn(core.Attention("stopping before a sign-in request has ended: sign in again if it is no longer accepted"))
	}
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
	if !a.allow(w, r, a.tested, "test") {
		return
	}
	writeWithin(w, llmTestCap)
	ctx, cancel := context.WithTimeout(r.Context(), llmTestCap)
	defer cancel()
	// No error of a model call or a sign-in repeats a key, a token, a reply's
	// body or its headers, so it can be shown.
	if err := core.TestLLMEndpoint(ctx, blocks[at].Endpoint); err != nil {
		reply := map[string]any{"ok": false, "message": err.Error()}
		if cause := core.CauseOf(err); cause != "" {
			reply["cause"] = cause
		}
		authReply(w, http.StatusOK, reply)
		return
	}
	authReply(w, http.StatusOK, map[string]any{"ok": true})
}

// reserve takes the web session's next turn in last, or says how long it has
// to wait.
func (a *llmAPI) reserve(last map[[sha256.Size]byte]time.Time, owner [sha256.Size]byte) time.Duration {
	now := a.host.Auth().now()
	a.mu.Lock()
	defer a.mu.Unlock()
	for key, at := range last {
		if now.Sub(at) >= llmTestEvery {
			delete(last, key)
		}
	}
	if at, ok := last[owner]; ok {
		return llmTestEvery - now.Sub(at)
	}
	last[owner] = now
	return 0
}

// allow is reserve for a request, which it answers if it has to wait.
func (a *llmAPI) allow(w http.ResponseWriter, r *http.Request, last map[[sha256.Size]byte]time.Time, what string) bool {
	wait := a.reserve(last, a.webSession(r))
	if wait <= 0 {
		return true
	}
	seconds := int(math.Ceil(wait.Seconds()))
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	authError(w, http.StatusTooManyRequests, "slow_down", map[string]any{
		"retryAfter": seconds, "message": "wait " + strconv.Itoa(seconds) + " seconds before the next " + what,
	})
	return false
}

// expireLocked drops the sign-ins whose time is up. One whose code is being
// exchanged stays until that has ended.
func (a *llmAPI) expireLocked(now time.Time) {
	maps.DeleteFunc(a.pending, func(_ string, p *pendingSignIn) bool { return !p.busy && !now.Before(p.expires) })
}

const signingOutMessage = "that provider is being signed out of: try again when it has ended"

// add keeps p and returns its id. A web session has one sign-in for each
// provider, and when there are signInsMax the oldest goes. One whose code is
// being exchanged is never dropped: refused then says why p was not kept.
func (a *llmAPI) add(p *pendingSignIn) (id, refused string) {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw) // never fails
	id = base64.RawURLEncoding.EncodeToString(raw)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireLocked(a.host.Auth().now())
	if a.signingOut[p.provider] {
		return "", signingOutMessage
	}
	for old, other := range a.pending {
		if other.owner == p.owner && other.provider == p.provider {
			if other.busy {
				return "", "your sign-in to that provider is being finished"
			}
			delete(a.pending, old)
		}
	}
	for len(a.pending) >= signInsMax {
		oldest := ""
		for old, other := range a.pending {
			if !other.busy && (oldest == "" || other.expires.Before(a.pending[oldest].expires)) {
				oldest = old
			}
		}
		if oldest == "" {
			return "", "too many sign-ins are being finished: try again shortly"
		}
		delete(a.pending, oldest)
	}
	a.pending[id] = p
	return id, ""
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

// configProviders is the Provider a config block names for each sign-in.
var configProviders = map[string]string{signin.OpenRouter: "openrouter", signin.ChatGPT: "openai", signin.Gemini: "gemini"}

// modelList is the models as the page is given them.
func modelList(models []signin.Model) []map[string]string {
	list := make([]map[string]string, len(models))
	for i, model := range models {
		list[i] = map[string]string{"slug": core.CleanReply(model.Slug, 100, false), "name": core.CleanReply(model.Name, 100, false)}
	}
	return list
}

// serveModels answers GET /api/llm/signin/models: the models the signed-in
// account may use. Only ChatGPT lists them.
func (a *llmAPI) serveModels(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("provider") != signin.ChatGPT {
		llmError(w, http.StatusBadRequest, "bad_provider", "only chatgpt lists models")
		return
	}
	manager := core.NewSignInManager()
	signedOut := func() bool {
		in, err := manager.SignedIn(r.Context())
		if err != nil {
			llmError(w, http.StatusInternalServerError, "signin_unreadable", err.Error())
			return true
		}
		if !in[signin.ChatGPT] {
			llmError(w, http.StatusNotFound, "not_signed_in", "sign in to ChatGPT first")
			return true
		}
		return false
	}
	if signedOut() || !a.allow(w, r, a.listed, "list of models") {
		return
	}
	writeWithin(w, signInExchange+signin.RenewalTime)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), signInExchange)
	defer cancel()
	models, err := manager.Models(ctx)
	if err != nil {
		// A renewal may have found the sign-in ended.
		if !signedOut() {
			llmError(w, http.StatusBadGateway, "list_failed", err.Error())
		}
		return
	}
	authReply(w, http.StatusOK, map[string]any{"models": modelList(models)})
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
		providers[i] = map[string]any{
			"provider": provider, "signedIn": in[provider], "pending": nil,
			// What a config block that uses this sign-in says.
			"auth": "signin", "configProvider": configProviders[provider],
		}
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
	id, refused := a.add(p)
	if refused != "" {
		llmError(w, http.StatusConflict, "busy", refused)
		return
	}
	authReply(w, http.StatusOK, pendingView(id, p))
}

// claim takes the sign-in id of owner for its exchange. It returns nil if there
// is none, and why if it cannot be finished now.
func (a *llmAPI) claim(id string, owner [sha256.Size]byte) (p *pendingSignIn, refused string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireLocked(a.host.Auth().now())
	p = a.pending[id]
	switch {
	case p == nil || p.owner != owner:
		return nil, ""
	case p.busy:
		return nil, "that sign-in is being finished"
	case a.signingOut[p.provider]:
		return nil, signingOutMessage
	}
	p.busy = true
	return p, ""
}

// release gives the sign-in id back, or with done drops it.
func (a *llmAPI) release(id string, p *pendingSignIn, done bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p.busy = false
	if done || !a.host.Auth().now().Before(p.expires) {
		delete(a.pending, id)
	}
}

func (a *llmAPI) serveFinish(w http.ResponseWriter, r *http.Request) {
	var body struct{ ID, Input string }
	if !readBodyUpTo(w, r, signInBodyMax, &body) {
		return
	}
	p, refused := a.claim(body.ID, a.webSession(r))
	switch {
	case refused != "":
		llmError(w, http.StatusConflict, "busy", refused)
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
	again := false
	err := func() (err error) {
		// Deferred: a sign-in left busy is never expired or replaced.
		defer func() {
			again = errors.Is(err, signin.ErrInput)
			a.release(body.ID, p, !again)
		}()
		return p.session.Finish(ctx, body.Input)
	}()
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
			reply["models"] = modelList(models)
		}
	}
	authReply(w, http.StatusOK, reply)
}

// beginSignOut holds off the sign-ins to provider until endSignOut, so that
// none undoes the sign-out. It reports false while a code for it is being
// exchanged, or it is being signed out of already.
func (a *llmAPI) beginSignOut(provider string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.pending {
		if p.provider == provider && p.busy {
			return false
		}
	}
	if a.signingOut[provider] {
		return false
	}
	a.signingOut[provider] = true
	return true
}

// endSignOut drops the sign-ins to provider that waited.
func (a *llmAPI) endSignOut(provider string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	maps.DeleteFunc(a.pending, func(_ string, p *pendingSignIn) bool { return p.provider == provider })
	delete(a.signingOut, provider)
}

func (a *llmAPI) serveSignOut(w http.ResponseWriter, r *http.Request) {
	provider, ok := readProvider(w, r)
	if !ok {
		return
	}
	if !a.beginSignOut(provider) {
		llmError(w, http.StatusConflict, "busy", "a sign-in to or out of that provider is under way: try again when it has ended")
		return
	}
	defer a.endSignOut(provider)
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
