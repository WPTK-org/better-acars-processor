package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// signedIn writes a token file beside a made-up config, with tokens that last.
func signedIn(t *testing.T, contents string) {
	t.Helper()
	dir := t.TempDir()
	old := core.ConfigFilePath
	core.ConfigFilePath = filepath.Join(dir, "config.yaml")
	t.Cleanup(func() { core.ConfigFilePath = old })
	if err := os.WriteFile(filepath.Join(dir, core.SignInFile), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

const chatGPTSignedIn = `{"chatgpt":{"client_id":"oaiapp_made-up","access_token":"made-up-access",
"refresh_token":"made-up-refresh","scope":"chatgpt.tokens.use.direct","expiry":"2100-01-01T00:00:00Z"}}`

func chatGPTEndpoint() core.LLMEndpoint {
	return core.LLMEndpoint{
		Provider: "openai", Auth: "signin", Model: "made-up", MessageTextLeavesThisMachine: true,
		SignIn: core.LLMSignIn{BackgroundUse: true},
	}
}

const okStream = `event: response.created
data: {"type":"response.created","response":{}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","delta":"{\"ok\":"}

event: response.output_text.delta
data: {"type":"response.output_text.delta","delta":" true}"}

data: {"type":"response.completed","response":{"usage":{"total_tokens":42}}}

`

func TestChatGPTRequest(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	signedIn(t, chatGPTSignedIn)
	server := testutil.NewFakeServer(t)
	server.Respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(okStream)) }
	t.Cleanup(core.SetProviderURL("openai", server.URL+"/v1"))

	if err := core.TestLLMEndpoint(context.Background(), chatGPTEndpoint()); err != nil {
		t.Fatal(err)
	}
	got := server.All()[0]
	var body map[string]any
	if err := json.Unmarshal([]byte(got.Body), &body); err != nil {
		t.Fatal(err)
	}
	if got.Header.Get("Authorization") != "Bearer made-up-access" || body["store"] != false || body["stream"] != true ||
		body["instructions"] == "" || body["text"] == nil {
		t.Errorf("sent %v %s", got.Header, got.Body)
	}
	for _, key := range []string{"max_output_tokens", "temperature", "reasoning", "messages"} {
		if _, ok := body[key]; ok {
			t.Errorf("sent %s", key)
		}
	}
}

// A refused or busy request is not sent again.
func TestChatGPTIsSentOnce(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	signedIn(t, chatGPTSignedIn)
	for _, status := range []int{401, 429, 503} {
		server := testutil.NewFakeServer(t)
		server.Respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }
		restore := core.SetProviderURL("openai", server.URL)
		err := core.TestLLMEndpoint(context.Background(), chatGPTEndpoint())
		restore()
		var refused *core.StatusError
		if !errors.As(err, &refused) || len(server.All()) != 1 || status == 429 && refused.RetryAfter == 0 {
			t.Errorf("%d: %d requests, %v", status, len(server.All()), err)
		}
	}
}

func TestResponsesStreams(t *testing.T) {
	event := func(data string) string { return "data: " + data + "\n\n" }
	delta := event(`{"type":"response.output_text.delta","delta":"CANARY"}`)
	for name, tc := range map[string]struct {
		stream          string
		text            string
		cutOff, refused bool
		err             string
	}{
		"text only at the end": {stream: event(`{"type":"response.completed","response":{"output":[{"content":[{"type":"output_text","text":"yes"}]}]}}`), text: "yes"},
		"no blank line":        {stream: "data: {\"type\":\"response.completed\"}"},
		"ended early":          {stream: delta, err: "before it was complete"},
		"nothing":              {stream: "", err: "before it was complete"},
		"failed": {
			stream: delta + event(`{"type":"response.failed","response":{"error":{"code":"subscription_sharing_usage_limit_exceeded","message":"CANARY"}}}`),
			err:    "usage limit",
		},
		"an unknown failure": {stream: event(`{"type":"error","code":"CANARY","message":"CANARY"}`), err: "reported that the reply failed"},
		"cut off":            {stream: event(`{"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"}}}`), cutOff: true},
		"filtered":           {stream: event(`{"type":"response.incomplete","response":{"incomplete_details":{"reason":"content_filter"}}}`), refused: true},
		"refusal":            {stream: event(`{"type":"response.refusal.delta","delta":"no"}`) + event(`{"type":"response.completed"}`), refused: true},
		"not JSON":           {stream: event(`CANARY`), err: "not JSON"},
		"a huge line":        {stream: "data: " + strings.Repeat("x", 2<<20), err: "stream broke"},
		"a huge text": {
			stream: strings.Repeat(event(`{"type":"response.output_text.delta","delta":"`+strings.Repeat("x", 1<<16)+`"}`), 6),
			err:    "larger than",
		},
		"a huge stream": {stream: strings.Repeat(event(`{"type":"response.in_progress","x":"`+strings.Repeat("x", 1<<19)+`"}`), 20), err: "larger than"},
	} {
		text, _, cutOff, refused, err := core.ResponsesReply(tc.stream)
		switch {
		case tc.err != "":
			if err == nil || !strings.Contains(err.Error(), tc.err) || strings.Contains(err.Error(), "CANARY") {
				t.Errorf("%s: %v", name, err)
			}
		case err != nil || text != tc.text || cutOff != tc.cutOff || refused != tc.refused:
			t.Errorf("%s: %q %v %v %v", name, text, cutOff, refused, err)
		}
	}
	if _, tokens, _, _, err := core.ResponsesReply(okStream); tokens != 42 || err != nil {
		t.Errorf("%d %v", tokens, err)
	}
}

func TestSignInProblems(t *testing.T) {
	warm := 0.5
	for name, tc := range map[string]struct {
		change func(*core.LLMEndpoint)
		want   string
	}{
		"no consent":       {func(e *core.LLMEndpoint) { e.SignIn.BackgroundUse = false }, "BackgroundUse"},
		"a URL":            {func(e *core.LLMEndpoint) { e.URL = "https://example.com/v1" }, "remove URL"},
		"a key":            {func(e *core.LLMEndpoint) { e.APIKey = "made-up" }, "APIKey"},
		"a temperature":    {func(e *core.LLMEndpoint) { e.Temperature = &warm }, "Temperature"},
		"another service":  {func(e *core.LLMEndpoint) { e.Provider = "xai" }, "openrouter, openai"},
		"gemini no client": {func(e *core.LLMEndpoint) { e.Provider = "gemini" }, "ClientID"},
		"an API":           {func(e *core.LLMEndpoint) { e.API = "chat" }, "remove API"},
		"gemini chat": {func(e *core.LLMEndpoint) {
			e.Provider, e.API, e.SignIn = "gemini", "chat", core.LLMSignIn{ClientID: "a", ClientSecret: "b"}
		}, "remove API"},
	} {
		e := chatGPTEndpoint()
		e.UserPrompt = "made-up"
		tc.change(&e)
		problems := errors.Join(e.EndpointInfo("LLM").Problems...)
		if problems == nil || !strings.Contains(problems.Error(), tc.want) {
			t.Errorf("%s: %v", name, problems)
		}
	}
	for _, provider := range []string{"openai", "openrouter"} {
		e := chatGPTEndpoint()
		e.Provider, e.UserPrompt = provider, "made-up"
		if problems := e.EndpointInfo("LLM").Problems; problems != nil {
			t.Errorf("%s: %v", provider, problems)
		}
	}
}

// Google documents OAuth for the native API alone.
func TestGeminiSignInAsksTheNativeAPI(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	signedIn(t, `{"gemini":{"client_id":"made-up-client","access_token":"made-up-access",
"refresh_token":"made-up-refresh","expiry":"2100-01-01T00:00:00Z"}}`)
	server := testutil.NewFakeServer(t)
	server.Respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{\"ok\": true}"}]}}]}`))
	}
	t.Cleanup(core.SetProviderURL("gemini", server.URL+"/v1beta/openai"))
	e := core.LLMEndpoint{
		Provider: "gemini", Auth: "signin", Model: "gemini-flash-latest", MessageTextLeavesThisMachine: true,
		SignIn: core.LLMSignIn{ClientID: "made-up-client", ClientSecret: "made-up-secret"},
		Google: core.LLMGoogle{Project: "made-up-project"}, UserPrompt: "made-up",
	}
	if problems := e.EndpointInfo("LLM").Problems; problems != nil {
		t.Fatal(problems)
	}
	if err := core.TestLLMEndpoint(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	got := server.All()[0]
	if got.Path != "/v1beta/models/gemini-flash-latest:generateContent" ||
		got.Header.Get("Authorization") != "Bearer made-up-access" || got.Header.Get("X-Goog-User-Project") != "made-up-project" ||
		!strings.Contains(got.Body, "systemInstruction") {
		t.Errorf("sent %s %v %s", got.Path, got.Header, got.Body)
	}
	// The token goes nowhere else.
	e.URL = server.URL
	if err := core.TestLLMEndpoint(context.Background(), e); err == nil || len(server.All()) != 1 {
		t.Errorf("%d requests, %v", len(server.All()), err)
	}
}

func TestOpenRouterSignInKeyIsSent(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	signedIn(t, `{"openrouter":{"key":"made-up-key"}}`)
	server := testutil.FakeModel(t, `{"ok": true}`)
	t.Cleanup(core.SetProviderURL("openrouter", server.URL))
	e := core.LLMEndpoint{Provider: "openrouter", Auth: "signin", Model: "made-up", MessageTextLeavesThisMachine: true}
	if err := core.TestLLMEndpoint(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if got := server.All()[0].Header.Get("Authorization"); got != "Bearer made-up-key" {
		t.Errorf("sent %q", got)
	}
}

// A sign-in's key or token goes to its own service over https and nowhere else,
// a URL left over from the default config included.
func TestSignInTokenStaysWithItsService(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	signedIn(t, `{"openrouter":{"key":"made-up-key"},`+chatGPTSignedIn[1:])
	other := testutil.FakeModel(t, `{"ok": true}`)
	for provider, own := range map[string]string{"openrouter": "openrouter.ai", "openai": "api.openai.com"} {
		e := chatGPTEndpoint()
		e.Provider = provider
		for _, url := range []string{"http://127.0.0.1:11434/v1", other.URL, "https://" + own + "/v1"} {
			e.URL = url
			err := core.TestLLMEndpoint(context.Background(), e)
			if err == nil || !strings.Contains(err.Error(), "remove URL") {
				t.Errorf("%s %s: %v", provider, url, err)
			}
			if _, err := core.SignInSends(e, url); err == nil {
				t.Errorf("%s %s: signed", provider, url)
			}
		}
		// Even if a request were built for another address.
		e.URL = ""
		for _, address := range []string{
			"http://127.0.0.1:11434/v1", other.URL, "http://" + own + "/v1", "https://" + own + ".example.com/v1",
			"https://" + own + ":8443/v1", "https://example.com/" + own,
		} {
			if header, err := core.SignInSends(e, address); err == nil || header.Get("Authorization") != "" {
				t.Errorf("%s: signed for %s", provider, address)
			}
		}
		if header, err := core.SignInSends(e, "https://"+own+"/v1"); err != nil || header.Get("Authorization") == "" {
			t.Errorf("%s: not signed for its own service: %v", provider, err)
		}
	}
	if len(other.All()) != 0 {
		t.Errorf("%d requests reached another service", len(other.All()))
	}
}
