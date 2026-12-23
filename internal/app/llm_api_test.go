package app_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// llmWeb is a signed-in Host with a config file and a clock the test moves.
type llmWeb struct {
	*authEnv
	cookie *http.Cookie
	now    time.Time
}

func newLLMWeb(t *testing.T, config string) *llmWeb {
	t.Helper()
	testutil.LLMEnv(t, core.LLMSettings{})
	e, cookie := signedInEnv(t)
	useConfigFile(t, e, config)
	w := &llmWeb{authEnv: e, cookie: cookie, now: time.Now()}
	e.a.SetClock(func() time.Time { return w.now })
	return w
}

// call makes a request with the cookie and decodes the answer.
func (e *llmWeb) call(method, path, body string, cookie *http.Cookie) (int, map[string]any, *httptest.ResponseRecorder) {
	e.t.Helper()
	w := e.do(method, path, &body, withCookie(cookie))
	var reply map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		e.t.Fatalf("%s %s: not JSON: %d %s", method, path, w.Code, w.Body)
	}
	return w.Code, reply, w
}

// want is a call that has to end with this status and, for a refusal, this code.
func (e *llmWeb) want(method, path, body string, status int, code string) map[string]any {
	e.t.Helper()
	got, reply, w := e.call(method, path, body, e.cookie)
	if got != status || code != "" && reply["error"] != code {
		e.t.Fatalf("%s %s %s: %d %s, want %d %s", method, path, body, got, w.Body, status, code)
	}
	if code != "" && code != "bad_json" && reply["message"] == nil {
		e.t.Errorf("%s %s: no message: %s", method, path, w.Body)
	}
	return reply
}

func llmFilterYAML(url, more string) string {
	return "Steps:\n  - Filter:\n      LLM:\n        URL: " + url + "\n        Model: made-up\n        UserPrompt: made-up\n" + more
}

const testBlock = `{"step":1,"module":"filter"}`

func TestLLMTestRoute(t *testing.T) {
	model := testutil.FakeModel(t, `{"ok": true}`)
	e := newLLMWeb(t, llmFilterYAML(model.URL, ""))
	if reply := e.want("POST", "/api/llm/test", testBlock, 200, ""); reply["ok"] != true {
		t.Fatalf("%v", reply)
	}
	// One each 10 seconds for a web session; another has its own.
	_, reply, w := e.call("POST", "/api/llm/test", testBlock, e.cookie)
	if w.Code != 429 || reply["error"] != "slow_down" || w.Header().Get("Retry-After") != "10" || reply["message"] == nil {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if code, _, w := e.call("POST", "/api/llm/test", testBlock, e.fresh()); code != 200 {
		t.Errorf("another session: %d %s", code, w.Body)
	}
	e.now = e.now.Add(10 * time.Second)
	e.want("POST", "/api/llm/test", testBlock, 200, "")
	if n := len(model.All()); n != 3 {
		t.Errorf("%d requests to the model", n)
	}
	// The request names a block, and nothing else.
	e.now = e.now.Add(10 * time.Second)
	for body, code := range map[string]string{
		`{"step":1,"module":"filter","url":"http://192.0.2.1/v1"}`: "bad_json",
		`{"step":1,"module":"filter","apiKey":"x"}`:                "bad_json",
		`{"provider":"openai"}`:                                    "bad_json",
		`{"step":0,"module":"filter"}`:                             "bad_block",
		`{"step":1,"module":"send"}`:                               "bad_block",
	} {
		e.want("POST", "/api/llm/test", body, 400, code)
	}
	e.want("POST", "/api/llm/test", `{"step":1,"module":"annotate"}`, 404, "no_block")
	e.want("POST", "/api/llm/test", `{"step":2,"module":"filter"}`, 404, "no_block")
	if err := os.WriteFile(core.ConfigFilePath, []byte("Steps: [{Filter: {Builtin: {RequireAllRegexMatches: ['(']}}}]"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.want("POST", "/api/llm/test", testBlock, 422, "config_invalid")
}

// A model that refuses is a result, and nothing of what it sent back or was sent
// is in it.
func TestLLMTestShowsNoSecret(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Secret", "canary-header")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, "canary-body canary-key")
	}))
	t.Cleanup(model.Close)
	e := newLLMWeb(t, llmFilterYAML(model.URL+"/canary-path", "        APIKey: canary-key\n"))
	_, reply, w := e.call("POST", "/api/llm/test", testBlock, e.cookie)
	message, _ := reply["message"].(string)
	if w.Code != 200 || reply["ok"] != false || !strings.Contains(message, "401") || strings.Contains(w.Body.String(), "canary") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestLLMTestOneAtATimeAndCapped(t *testing.T) {
	entered, release := make(chan struct{}, 4), make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body) // or the server does not see the client leave
		entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(model.Close)
	t.Cleanup(func() { close(release) })
	// The block asks for longer than the cap.
	e := newLLMWeb(t, llmFilterYAML(model.URL, "        Timeout: 600\n"))
	t.Cleanup(app.SetLLMTestCap(2 * time.Second))
	other := e.fresh()
	done := make(chan *httptest.ResponseRecorder)
	go func() {
		body := testBlock
		done <- e.do("POST", "/api/llm/test", &body, withCookie(e.cookie))
	}()
	<-entered
	if code, reply, w := e.call("POST", "/api/llm/test", testBlock, other); code != 409 || reply["error"] != "busy" {
		t.Errorf("a second test: %d %s", code, w.Body)
	}
	select {
	case w := <-done:
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":false`) {
			t.Errorf("%d %s", w.Code, w.Body)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the cap did not end the test")
	}
}

// signInService is made-up sign-in services for one test.
type signInService struct {
	*httptest.Server
	key   *rsa.PrivateKey
	nonce string
}

func newSignInService(t *testing.T) *signInService {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s := &signInService{key: key}
	b64 := base64.RawURLEncoding.EncodeToString
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		reply := func(a any) { _ = json.NewEncoder(w).Encode(a) }
		switch r.URL.Path {
		case "/keys":
			reply(map[string]string{"key": "canary-key"})
		case "/google/token":
			if r.PostForm.Get("client_secret") != "canary-client-secret" || r.PostForm.Get("code") != "made-up-code" {
				w.WriteHeader(http.StatusBadRequest)
				reply(map[string]string{"error": "invalid_grant", "error_description": "canary-body"})
				return
			}
			reply(map[string]any{
				"access_token": "canary-access", "refresh_token": "canary-refresh", "expires_in": 3600,
				"scope": "https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/generative-language.retriever",
			})
		case "/token":
			part := func(a any) string { data, _ := json.Marshal(a); return b64(data) }
			signed := part(map[string]string{"alg": "RS256", "kid": "1"}) + "." + part(map[string]any{
				"iss": s.URL, "aud": "oaiapp_made-up", "sub": "person-1", "exp": 4102444800, "nonce": s.nonce,
			})
			digest := sha256.Sum256([]byte(signed))
			signature, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
			reply(map[string]any{
				"access_token": "canary-access", "refresh_token": "canary-refresh", "expires_in": 3600,
				"scope": "openid offline_access chatgpt.tokens.use.direct", "id_token": signed + "." + b64(signature),
			})
		case "/discovery":
			reply(map[string]string{"jwks_uri": s.URL + "/jwks", "revocation_endpoint": s.URL + "/revoke"})
		case "/jwks":
			reply(map[string]any{"keys": []any{map[string]string{
				"kty": "RSA", "kid": "1", "n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes()),
			}}})
		case "/models":
			reply(map[string]any{"models": []any{
				map[string]string{"slug": "shown", "display_name": "Shown", "visibility": "list"},
				map[string]string{"slug": "hidden", "visibility": "hide"},
			}})
		case "/revoke":
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(s.Close)
	old := core.SignInEndpoints
	t.Cleanup(func() { core.SignInEndpoints = old })
	core.SignInEndpoints.OpenRouterKeys = s.URL + "/keys"
	core.SignInEndpoints.GoogleToken = s.URL + "/google/token"
	core.SignInEndpoints.GoogleRevoke = s.URL + "/revoke"
	core.SignInEndpoints.ChatGPTToken = s.URL + "/token"
	core.SignInEndpoints.ChatGPTIssuer = s.URL
	core.SignInEndpoints.ChatGPTDiscovery = s.URL + "/discovery"
	core.SignInEndpoints.ChatGPTModels = s.URL + "/models"
	return s
}

const geminiYAML = `Steps:
  - Filter:
      LLM:
        Provider: gemini
        Auth: signin
        SignIn: {ClientID: made-up-client, ClientSecret: canary-client-secret}
        Model: made-up
        UserPrompt: made-up
        MessageTextLeavesThisMachine: true
`

// start begins a sign-in and returns its id and the address's query.
func (e *llmWeb) start(provider string) (string, url.Values) {
	e.t.Helper()
	reply := e.want("POST", "/api/llm/signin/start", `{"provider":"`+provider+`"}`, 200, "")
	u, err := url.Parse(reply["url"].(string))
	if err != nil {
		e.t.Fatal(err)
	}
	if reply["provider"] != provider || reply["expiresAt"] == "" {
		e.t.Errorf("%v", reply)
	}
	return reply["id"].(string), u.Query()
}

func finishBody(id, input string) string {
	body, _ := json.Marshal(map[string]string{"id": id, "input": input})
	return string(body)
}

// providerStatus is the entry of GET /api/llm/signin for one provider.
func (e *llmWeb) providerStatus(provider string, cookie *http.Cookie) map[string]any {
	e.t.Helper()
	code, reply, w := e.call("GET", "/api/llm/signin", "", cookie)
	if code != 200 || strings.Contains(w.Body.String(), "canary") {
		e.t.Fatalf("%d %s", code, w.Body)
	}
	for _, p := range reply["providers"].([]any) {
		if p := p.(map[string]any); p["provider"] == provider {
			return p
		}
	}
	e.t.Fatalf("no %s in %s", provider, w.Body)
	return nil
}

func TestLLMSignInRoutes(t *testing.T) {
	logs := testutil.CaptureLogs(t)
	newSignInService(t)
	e := newLLMWeb(t, geminiYAML)

	if p := e.providerStatus("gemini", e.cookie); p["signedIn"] != false || p["pending"] != nil || p["clientConfigured"] != true {
		t.Errorf("%v", p)
	}
	if _, err := os.Stat(filepath.Join(e.dir, core.SignInFile+".lock")); err == nil {
		t.Error("asking for the status made a file")
	}
	id, q := e.start("gemini")
	if q.Get("client_id") != "made-up-client" || !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") || q.Get("code_challenge") == "" {
		t.Errorf("%v", q)
	}
	if p := e.providerStatus("gemini", e.cookie); p["pending"].(map[string]any)["id"] != id {
		t.Errorf("%v", p)
	}
	// Another web session neither sees it nor finishes it.
	other := e.fresh()
	if p := e.providerStatus("gemini", other); p["pending"] != nil {
		t.Errorf("another session sees %v", p)
	}
	if code, reply, w := e.call("POST", "/api/llm/signin/finish", finishBody(id, "made-up-code"), other); code != 404 || reply["error"] != "no_signin" {
		t.Errorf("another session: %d %s", code, w.Body)
	}
	// What cannot be read may be pasted again.
	e.want("POST", "/api/llm/signin/finish", finishBody(id, "junk"), 422, "bad_input")
	callback := q.Get("redirect_uri") + "?code=made-up-code&state=" + q.Get("state")
	if reply := e.want("POST", "/api/llm/signin/finish", finishBody(id, callback), 200, ""); reply["signedIn"] != true || reply["provider"] != "gemini" {
		t.Errorf("%v", reply)
	}
	// It works once.
	e.want("POST", "/api/llm/signin/finish", finishBody(id, callback), 404, "no_signin")
	if p := e.providerStatus("gemini", e.cookie); p["signedIn"] != true || p["pending"] != nil {
		t.Errorf("%v", p)
	}
	if reply := e.want("POST", "/api/llm/signout", `{"provider":"gemini"}`, 200, ""); reply["message"] != "Signed out." {
		t.Errorf("%v", reply)
	}
	if p := e.providerStatus("gemini", e.cookie); p["signedIn"] != false {
		t.Errorf("%v", p)
	}

	// A refused exchange ends the sign-in, without the service's words.
	id, _ = e.start("gemini")
	reply := e.want("POST", "/api/llm/signin/finish", finishBody(id, "wrong-made-up-code"), 422, "signin_failed")
	if message := reply["message"].(string); !strings.Contains(message, "invalid_grant") || strings.Contains(message, "canary") {
		t.Errorf("%v", reply)
	}
	e.want("POST", "/api/llm/signin/finish", finishBody(id, "made-up-code"), 404, "no_signin")

	// openrouter shows a code, so it has no redirect.
	id, q = e.start("openrouter")
	if q.Has("callback_url") {
		t.Errorf("%v", q)
	}
	e.want("POST", "/api/llm/signin/finish", finishBody(id, "made-up-code"), 200, "")
	if p := e.providerStatus("openrouter", e.cookie); p["signedIn"] != true {
		t.Errorf("%v", p)
	}
	if strings.Contains(logs.String(), "canary") || strings.Contains(logs.String(), "made-up-code") {
		t.Errorf("a secret was logged:\n%s", logs)
	}
}

func TestLLMSignInChatGPTListsModels(t *testing.T) {
	service := newSignInService(t)
	e := newLLMWeb(t, "")
	reply := e.want("POST", "/api/llm/signin/start", `{"provider":"chatgpt"}`, 200, "")
	u, err := url.Parse(reply["url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	service.nonce = u.Query().Get("nonce")
	if !strings.Contains(reply["notice"].(string), "ChatGPT plan") {
		t.Errorf("%v", reply)
	}
	callback := u.Query().Get("redirect_uri") + "?code=made-up-code&client_id=oaiapp_made-up&state=" + u.Query().Get("state")
	_, done, w := e.call("POST", "/api/llm/signin/finish", finishBody(reply["id"].(string), callback), e.cookie)
	models, _ := json.Marshal(done["models"])
	if w.Code != 200 || string(models) != `[{"name":"Shown","slug":"shown"}]` || strings.Contains(w.Body.String(), "canary") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestLLMSignInLimits(t *testing.T) {
	newSignInService(t)
	e := newLLMWeb(t, "")
	e.want("POST", "/api/llm/signin/start", `{"provider":"gemini"}`, 422, "no_client")
	if p := e.providerStatus("gemini", e.cookie); p["clientConfigured"] != false {
		t.Errorf("%v", p)
	}
	for _, path := range []string{"/api/llm/signin/start", "/api/llm/signout"} {
		e.want("POST", path, `{"provider":"other"}`, 400, "bad_provider")
		e.want("POST", path, `{"provider":"openrouter","clientId":"x"}`, 400, "bad_json")
	}

	// A new start replaces the session's earlier one.
	first, _ := e.start("openrouter")
	second, _ := e.start("openrouter")
	e.want("POST", "/api/llm/signin/finish", finishBody(first, "made-up-code"), 404, "no_signin")
	// It runs out.
	e.now = e.now.Add(15 * time.Minute)
	e.want("POST", "/api/llm/signin/finish", finishBody(second, "made-up-code"), 404, "no_signin")
	// A sign-out drops one that waits.
	third, _ := e.start("openrouter")
	e.want("POST", "/api/llm/signout", `{"provider":"openrouter"}`, 200, "")
	e.want("POST", "/api/llm/signin/finish", finishBody(third, "made-up-code"), 404, "no_signin")
	// Only so many wait at once: the oldest goes.
	var ids []string
	var cookies []*http.Cookie
	for range 9 {
		e.now = e.now.Add(time.Second)
		cookies = append(cookies, e.fresh())
		_, reply, _ := e.call("POST", "/api/llm/signin/start", `{"provider":"openrouter"}`, cookies[len(cookies)-1])
		ids = append(ids, reply["id"].(string))
	}
	for i, want := range map[int]int{0: 404, 1: 200, 8: 200} {
		if code, _, w := e.call("POST", "/api/llm/signin/finish", finishBody(ids[i], "made-up-code"), cookies[i]); code != want {
			t.Errorf("sign-in %d: %d %s", i, code, w.Body)
		}
	}
	// The POSTs are held to the page's own origin.
	body := `{"provider":"openrouter"}`
	for _, path := range []string{"/api/llm/test", "/api/llm/signin/start", "/api/llm/signin/finish", "/api/llm/signout"} {
		w := e.do("POST", path, &body, withCookie(e.cookie), withHeader("Origin", "https://evil.example"))
		if w.Code != 403 {
			t.Errorf("%s from another site: %d", path, w.Code)
		}
	}
}
