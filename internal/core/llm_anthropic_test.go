package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// messagesReply is a reply of the Messages API, thinking first.
func messagesReply(content, stop string) string {
	b, err := json.Marshal(map[string]any{
		"type": "message", "stop_reason": stop,
		"content": []any{
			map[string]any{"type": "thinking", "thinking": "", "signature": "made-up"},
			map[string]any{"type": "text", "text": content},
		},
		"usage": map[string]any{"input_tokens": 60, "output_tokens": 30, "cache_creation_input_tokens": 6, "cache_read_input_tokens": 4},
	})
	if err != nil {
		panic(err)
	}
	return string(b)
}

func answering(t *testing.T, reply string) *testutil.FakeServer {
	t.Helper()
	server := testutil.NewFakeServer(t)
	server.Respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, reply) }
	return server
}

func TestMessagesRequest(t *testing.T) {
	s := testutil.LLMEnv(t, core.LLMSettings{})
	server := answering(t, messagesReply(testutil.Yes, "end_turn"))
	f := testutil.LLMFilter(server.URL)
	f.Provider, f.APIKey, f.Temperature, f.ReasoningEffort = "anthropic", "made-up-key", new(0.5), "low"
	if _, _, err := f.Filter(s, testutil.ReceivedMessage()); err != nil {
		t.Fatal(err)
	}
	got := server.All()[0]
	if got.Path != "/v1/messages" || got.Header.Get("X-Api-Key") != "made-up-key" || got.Header.Get("Authorization") != "" ||
		got.Header.Get("Anthropic-Version") != "2026-10-21" {
		t.Errorf("path %s, headers %v", got.Path, got.Header)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(got.Body), &body); err != nil {
		t.Fatal(err)
	}
	output, _ := body["output_config"].(map[string]any)
	format, _ := output["format"].(map[string]any)
	if body["model"] != "made-up" || body["max_tokens"] != 512.0 || body["system"] == "" || output["effort"] != "low" ||
		format["type"] != "json_schema" || format["schema"] == nil || len(body) != 5 {
		t.Errorf("sent %s", got.Body)
	}
	message, _ := body["messages"].([]any)[0].(map[string]any)
	if len(body["messages"].([]any)) != 1 || message["role"] != "user" {
		t.Errorf("sent %s", got.Body)
	}
	if u := usage(t); u.Tokens != 100 {
		t.Errorf("usage %+v", u)
	}
}

func TestMessagesStopReasons(t *testing.T) {
	for stop, want := range map[string]string{
		"refusal":                       "refused",
		"max_tokens":                    "cut off",
		"model_context_window_exceeded": "cut off",
		"schema_enforcement_failed":     "schema",
	} {
		t.Run(stop, func(t *testing.T) {
			s := testutil.LLMEnv(t, core.LLMSettings{})
			server := answering(t, messagesReply(testutil.Yes, stop))
			f := testutil.LLMFilter(server.URL)
			f.Provider = "anthropic"
			// A message can bring each on, so the others are still asked.
			for i := range core.BreakerFailures + 2 {
				m := testutil.ReceivedMessage()
				m[core.ACARSProcessorPrefix+"MessageText"] = strings.Repeat("s", i+1)
				if _, _, err := f.Filter(s, m); err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("%v", err)
				}
			}
			if n := len(server.All()); n != core.BreakerFailures+2 {
				t.Errorf("%d requests", n)
			}
		})
	}
}

func TestMessagesNotAMessage(t *testing.T) {
	s := testutil.LLMEnv(t, core.LLMSettings{})
	server := answering(t, testutil.ChatReply("CANARY", "stop", 1))
	f := testutil.LLMFilter(server.URL)
	f.Provider = "anthropic"
	if _, _, err := f.Filter(s, testutil.ReceivedMessage()); err == nil || strings.Contains(err.Error(), "CANARY") {
		t.Errorf("%v", err)
	}
}

// API overrides what the provider speaks, both ways. A config with only the URL
// keeps the OpenAI-compatible route.
func TestAPIOverride(t *testing.T) {
	for _, tc := range []struct{ provider, api, path, header string }{
		{"anthropic", "chat", "/v1/chat/completions", "Authorization"},
		{"", "messages", "/v1/messages", "X-Api-Key"},
		{"azure", "messages", "/v1/messages", "X-Api-Key"},
		{"", "", "/v1/chat/completions", "Authorization"},
	} {
		got, _ := sentBody2(t, tc.provider, tc.api)
		if got.Path != tc.path || got.Header.Get(tc.header) == "" {
			t.Errorf("%+v: path %s, headers %v", tc, got.Path, got.Header)
		}
	}
	e := core.LLMEndpoint{URL: "https://api.anthropic.com/v1", API: "morse", Model: "m", UserPrompt: "x", MessageTextLeavesThisMachine: true}
	if err := errors.Join(e.EndpointInfo("LLM").Problems...); err == nil || !strings.Contains(err.Error(), "API") {
		t.Errorf("%v", err)
	}
}

func sentBody2(t *testing.T, provider, api string) (testutil.FakeRequest, error) {
	t.Helper()
	s := testutil.LLMEnv(t, core.LLMSettings{})
	server := testutil.NewFakeServer(t)
	server.Respond = func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, verdictReply(r.URL.Path)) }
	f := testutil.LLMFilter(server.URL)
	f.Provider, f.API, f.APIKey = provider, api, "made-up-key"
	_, _, err := f.Filter(s, testutil.ReceivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	return server.All()[0], err
}

func TestMessagesForACloud(t *testing.T) {
	address, header, body, err := core.CloudMessages(core.LLMRequest{
		Endpoint: core.LLMEndpoint{Model: "claude"}, Schema: core.LLMSchema{"ok": "boolean"}, MaxTokens: 5,
	}, "https://cloud.invalid/claude:rawPredict", "vertex-2023-10-16")
	if err != nil {
		t.Fatal(err)
	}
	if address != "https://cloud.invalid/claude:rawPredict" || header.Get("Anthropic-Version") != "" ||
		body["anthropic_version"] != "vertex-2023-10-16" || body["model"] != nil {
		t.Errorf("%s %v %v", address, header, body)
	}
}

// identity is a token endpoint and a model behind it.
type identity struct {
	server    *testutil.FakeServer
	exchanges atomic.Int32
	// The status the model answers in place of a verdict, when not 0.
	status atomic.Int32
}

func newIdentity(t *testing.T) *identity {
	t.Helper()
	id := &identity{server: testutil.NewFakeServer(t)}
	id.server.Respond = func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/token") {
			n := id.exchanges.Add(1)
			_, _ = io.WriteString(w, `{"access_token":"access-`+strings.Repeat("i", int(n))+`","token_type":"Bearer","expires_in":3600}`)
			return
		}
		if status := id.status.Load(); status != 0 {
			w.WriteHeader(int(status))
			return
		}
		_, _ = io.WriteString(w, verdictReply(r.URL.Path))
	}
	t.Cleanup(core.SetTokenURLs(id.server.URL))
	t.Cleanup(core.SetAPIOrigin(id.server.URL))
	return id
}

func jwtFile(t *testing.T, jwt string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "jwt")
	if err := os.WriteFile(path, []byte(jwt+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (id *identity) requests(suffix string) (found []testutil.FakeRequest) {
	for _, r := range id.server.All() {
		if strings.HasSuffix(r.Path, suffix) {
			found = append(found, r)
		}
	}
	return found
}

func TestAnthropicFederation(t *testing.T) {
	s := testutil.LLMEnv(t, core.LLMSettings{})
	id := newIdentity(t)
	path := jwtFile(t, "jwt-one")
	f := testutil.LLMFilter(id.server.URL)
	f.Provider, f.Auth = "anthropic", "anthropicfederation"
	f.Anthropic = core.LLMAnthropic{FederationRuleID: "fdrl_x", OrganizationID: "org", WorkspaceID: "wrkspc_x", IdentityTokenFile: path}
	ask := func(filter string) error {
		m := testutil.ReceivedMessage()
		m[core.ACARSProcessorPrefix+"MessageText"] = filter
		_, _, err := f.Filter(s, m)
		return err
	}
	if err := ask("first"); err != nil {
		t.Fatal(err)
	}
	// A step with another model shares the token: the same JWT is not sent twice.
	f.Model = "another"
	if err := ask("second"); err != nil {
		t.Fatal(err)
	}
	exchanges, asked := id.requests("/token"), id.requests("/messages")
	if len(exchanges) != 1 || len(asked) != 2 || asked[1].Header.Get("Authorization") != "Bearer access-i" || asked[1].Header.Get("X-Api-Key") != "" {
		t.Fatalf("%d exchanges, %+v", len(exchanges), asked)
	}
	var sent map[string]string
	if err := json.Unmarshal([]byte(exchanges[0].Body), &sent); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"grant_type": "urn:ietf:params:oauth:grant-type:jwt-bearer", "assertion": "jwt-one",
		"federation_rule_id": "fdrl_x", "organization_id": "org", "workspace_id": "wrkspc_x",
	}
	if len(sent) != len(want) || exchanges[0].Header.Get("Anthropic-Beta") != "oauth-2025-04-20,oidc-federation-2026-04-01" {
		t.Errorf("sent %v %v", sent, exchanges[0].Header)
	}
	for name, value := range want {
		if sent[name] != value {
			t.Errorf("%s: %q", name, sent[name])
		}
	}
	// Refused while the file holds the same JWT: there is nothing to exchange it
	// for, so the token is kept.
	id.status.Store(403)
	if err := ask("third"); err == nil || len(id.requests("/token")) != 1 {
		t.Errorf("%d exchanges, %v", len(id.requests("/token")), err)
	}
	// Refused with a new JWT in the file: it is exchanged and tried once.
	if err := os.WriteFile(path, []byte("jwt-two"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := len(id.requests("/messages"))
	if err := ask("fourth"); err == nil {
		t.Error("no error")
	}
	if exchanges = id.requests("/token"); len(exchanges) != 2 || !strings.Contains(exchanges[1].Body, "jwt-two") || len(id.requests("/messages")) != before+2 {
		t.Errorf("%d exchanges, %d requests", len(exchanges), len(id.requests("/messages"))-before)
	}
}

func TestOpenAIFederation(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	id := newIdentity(t)
	e := core.LLMEndpoint{
		Provider: "openai", URL: id.server.URL + "/v1", Model: "m", Auth: "openaifederation",
		OpenAI: core.LLMOpenAI{IdentityProviderID: "idp", ServiceAccountID: "svc", SubjectTokenFile: jwtFile(t, "subject-jwt")},
	}
	id.server.Respond = func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/token") {
			_, _ = io.WriteString(w, `{"access_token":"openai-access","expires_in":3600}`)
			return
		}
		_, _ = io.WriteString(w, testutil.ChatReply(`{"ok": true}`, "stop", 1))
	}
	if err := core.TestLLMEndpoint(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	var sent map[string]string
	if err := json.Unmarshal([]byte(id.requests("/openai/token")[0].Body), &sent); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 5 || sent["grant_type"] != "urn:ietf:params:oauth:grant-type:token-exchange" ||
		sent["subject_token_type"] != "urn:ietf:params:oauth:token-type:jwt" || sent["subject_token"] != "subject-jwt" ||
		sent["identity_provider_id"] != "idp" || sent["service_account_id"] != "svc" {
		t.Errorf("sent %v", sent)
	}
	if got := id.requests("/chat/completions")[0]; got.Header.Get("Authorization") != "Bearer openai-access" {
		t.Errorf("headers %v", got.Header)
	}
}

// Errors of the exchange repeat neither the JWT nor the reply.
func TestExchangeErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		reply  string
		want   string
	}{
		"refused":     {401, `{"error":"CANARY-BODY"}`, "401"},
		"redirect":    {307, ``, "307"},
		"not JSON":    {200, `CANARY-BODY`, "no usable access token"},
		"no token":    {200, `{"expires_in":60}`, "no usable access token"},
		"no lifetime": {200, `{"access_token":"a"}`, "no usable access token"},
		"a newline":   {200, `{"access_token":"a\nCANARY-BODY","expires_in":60}`, "no usable access token"},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.LLMEnv(t, core.LLMSettings{})
			server := testutil.NewFakeServer(t)
			server.Respond = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", "/elsewhere")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.reply)
			}
			t.Cleanup(core.SetTokenURLs(server.URL))
			t.Cleanup(core.SetAPIOrigin(server.URL))
			e := core.LLMEndpoint{
				Provider: "anthropic", URL: server.URL + "/v1", Model: "m", Auth: "anthropicfederation",
				Anthropic: core.LLMAnthropic{FederationRuleID: "r", OrganizationID: "o", IdentityTokenFile: jwtFile(t, "CANARY-JWT")},
			}
			err := core.TestLLMEndpoint(context.Background(), e)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "CANARY") || len(server.All()) != 1 {
				t.Errorf("%d requests, %v", len(server.All()), err)
			}
		})
	}
}

// Text stays on this machine: so does the identity token.
func TestAnthropicSettings(t *testing.T) {
	federation := core.LLMAnthropic{FederationRuleID: "r", OrganizationID: "o", IdentityTokenFile: "f"}
	openai := core.LLMOpenAI{IdentityProviderID: "i", ServiceAccountID: "s", SubjectTokenFile: "f"}
	for name, tc := range map[string]struct {
		e    core.LLMEndpoint
		want string
	}{
		"federation":           {core.LLMEndpoint{Provider: "anthropic", Auth: "anthropicfederation", Anthropic: federation}, ""},
		"federation unset":     {core.LLMEndpoint{Provider: "anthropic", Auth: "anthropicfederation"}, "FederationRuleID"},
		"federation elsewhere": {core.LLMEndpoint{Provider: "openai", Auth: "anthropicfederation", Anthropic: federation}, "Provider: anthropic"},
		"federation and key":   {core.LLMEndpoint{Provider: "anthropic", Auth: "anthropicfederation", Anthropic: federation, APIKey: "CANARY"}, "remove APIKey"},
		"antcli":               {core.LLMEndpoint{Provider: "anthropic", Auth: "antcli"}, ""},
		"antcli elsewhere":     {core.LLMEndpoint{Auth: "antcli"}, "Provider: anthropic"},
		"antcli flag":          {core.LLMEndpoint{Provider: "anthropic", Auth: "antcli", Anthropic: core.LLMAnthropic{Profile: "--CANARY"}}, "Profile"},
		"openai":               {core.LLMEndpoint{Provider: "openai", Auth: "openaifederation", OpenAI: openai}, ""},
		"openai unset":         {core.LLMEndpoint{Provider: "openai", Auth: "openaifederation"}, "IdentityProviderID"},
		"openai elsewhere":     {core.LLMEndpoint{Provider: "xai", Auth: "openaifederation", OpenAI: openai}, "Provider: openai"},
	} {
		tc.e.Model, tc.e.UserPrompt, tc.e.MessageTextLeavesThisMachine = "m", "x", true
		if tc.e.Provider == "" {
			tc.e.URL = "http://127.0.0.1:1/v1"
		}
		problems := errors.Join(tc.e.EndpointInfo("LLM").Problems...)
		switch {
		case tc.want == "" && problems != nil:
			t.Errorf("%s: %v", name, problems)
		case tc.want != "" && (problems == nil || !strings.Contains(problems.Error(), tc.want) || strings.Contains(problems.Error(), "CANARY")):
			t.Errorf("%s: %v", name, problems)
		}
	}
	e := core.LLMEndpoint{Anthropic: federation, OpenAI: openai}
	dir := t.TempDir()
	e.ResolvePaths(dir)
	if e.Anthropic.IdentityTokenFile != filepath.Join(dir, "f") || e.OpenAI.SubjectTokenFile != filepath.Join(dir, "f") {
		t.Errorf("%+v", e)
	}
}
