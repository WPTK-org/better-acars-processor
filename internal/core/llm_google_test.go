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
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// noGoogle hides this machine's own Google settings. The metadata server is at
// address, so that nothing looks for one on the network.
func noGoogle(t *testing.T, address string) {
	t.Helper()
	home := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA"} {
		t.Setenv(name, home)
	}
	for _, name := range []string{"GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_QUOTA_PROJECT"} {
		t.Setenv(name, "")
	}
	t.Setenv("GCE_METADATA_HOST", strings.TrimPrefix(address, "http://"))
}

// fakeGemini is a model service and the metadata server, which gives the token.
func fakeGemini(t *testing.T, status int, reply string) *testutil.FakeServer {
	t.Helper()
	server := testutil.NewFakeServer(t)
	server.Respond = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Metadata-Flavor", "Google")
		switch {
		case strings.HasSuffix(r.URL.Path, "/token"):
			_, _ = io.WriteString(w, `{"access_token":"google-token","expires_in":3600,"token_type":"Bearer"}`)
		case strings.HasSuffix(r.URL.Path, "/project/project-id"):
			_, _ = io.WriteString(w, "metadata-project")
		default:
			w.WriteHeader(status)
			_, _ = io.WriteString(w, reply)
		}
	}
	noGoogle(t, server.URL)
	return server
}

// asked is what the model service was sent, the token requests aside.
func asked(server *testutil.FakeServer) (requests []testutil.FakeRequest) {
	for _, r := range server.All() {
		if !strings.HasPrefix(r.Path, "/computeMetadata/") {
			requests = append(requests, r)
		}
	}
	return requests
}

func nativeReply(finish, text string) string {
	b, err := json.Marshal(map[string]any{
		"candidates": []any{map[string]any{"finishReason": finish, "content": map[string]any{"parts": []any{
			map[string]any{"text": "thinking", "thought": true}, map[string]any{"text": text},
		}}}},
		"usageMetadata": map[string]any{"totalTokenCount": 42},
	})
	if err != nil {
		panic(err)
	}
	return string(b)
}

func googleFilter(t *testing.T, url, provider, model string, change func(f *filters.LLMFilter)) (bool, error) {
	t.Helper()
	s := testutil.LLMEnv(t, core.LLMSettings{})
	f := testutil.LLMFilter(url)
	f.Provider, f.Model, f.Auth = provider, model, "adc"
	if change != nil {
		change(&f)
	}
	filtered, _, err := f.Filter(s, testutil.ReceivedMessage())
	return filtered, err
}

func decodeBody(t *testing.T, body string) (m map[string]any) {
	t.Helper()
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestVertexRequests(t *testing.T) {
	for _, tc := range []struct {
		model, effort string
		temperature   *float64
		sentModel     string
		sentEffort    any
		hasTemp       bool
	}{
		{"gemini-2.5-flash", "", nil, "google/gemini-2.5-flash", "none", true},
		{"google/gemini-2.5-pro", "", nil, "google/gemini-2.5-pro", "low", true},
		{"gemini-3.1-pro-preview", "none", nil, "google/gemini-3.1-pro-preview", "low", true},
		{"gemini-3.5-flash", "", nil, "google/gemini-3.5-flash", "minimal", true},
		{"gemini-3.6-flash", "", new(0.5), "google/gemini-3.6-flash", "minimal", false},
		{"gemini-4-neon", "high", nil, "google/gemini-4-neon", "high", false},
		{"gemini-flash-latest", "", nil, "google/gemini-flash-latest", nil, false},
		{"gemini-3.6-flash", "omit", nil, "google/gemini-3.6-flash", nil, false},
		{"meta/llama-made-up", "", nil, "meta/llama-made-up", nil, true},
		{"openai/gpt-oss-made-up", "low", nil, "openai/gpt-oss-made-up", "low", true},
	} {
		t.Run(tc.model+tc.effort, func(t *testing.T) {
			server := fakeGemini(t, http.StatusOK, testutil.ChatReply(testutil.Yes, "stop", 10))
			if _, err := googleFilter(t, server.URL, "vertex", tc.model, func(f *filters.LLMFilter) {
				f.ReasoningEffort, f.Temperature = tc.effort, tc.temperature
			}); err != nil {
				t.Fatal(err)
			}
			got := asked(server)[0]
			body := decodeBody(t, got.Body)
			_, hasTemp := body["temperature"]
			if got.Path != "/v1/chat/completions" || got.Header.Get("Authorization") != "Bearer google-token" {
				t.Errorf("path %s, headers %v", got.Path, got.Header)
			}
			if body["model"] != tc.sentModel || body["reasoning_effort"] != tc.sentEffort || hasTemp != tc.hasTemp {
				t.Errorf("model %v, effort %v, temperature %v", body["model"], body["reasoning_effort"], body["temperature"])
			}
		})
	}
}

// Vertex AI with no key and no Auth uses application default credentials.
func TestVertexUnsetAuth(t *testing.T) {
	server := fakeGemini(t, http.StatusOK, testutil.ChatReply(testutil.Yes, "stop", 10))
	if _, err := googleFilter(t, server.URL, "vertex", "gemini-2.5-flash", func(f *filters.LLMFilter) { f.Auth = "" }); err != nil {
		t.Fatal(err)
	}
	if got := asked(server)[0].Header.Get("Authorization"); got != "Bearer google-token" {
		t.Error(got)
	}
}

func TestVertexRefusesClaude(t *testing.T) {
	server := fakeGemini(t, http.StatusOK, "")
	_, err := googleFilter(t, server.URL, "vertex", "claude-made-up", nil)
	if err == nil || !strings.Contains(err.Error(), "not supported") || len(server.All()) != 0 {
		t.Error(err)
	}
}

func TestGeminiNativeRequest(t *testing.T) {
	for _, tc := range []struct {
		model, effort string
		thinking      string
		hasTemp       bool
	}{
		{"gemini-2.5-flash", "", `{"thinkingBudget":0}`, true},
		{"gemini-2.5-flash", "medium", `{"thinkingBudget":8192}`, true},
		{"models/gemini-3.5-flash", "", `{"thinkingLevel":"MINIMAL"}`, true},
		{"google/gemini-3.6-flash", "high", `{"thinkingLevel":"HIGH"}`, false},
		{"gemini-3.1-pro-preview", "omit", `null`, true},
		{"gemma-made-up", "", `null`, true},
	} {
		t.Run(tc.model+tc.effort, func(t *testing.T) {
			server := fakeGemini(t, http.StatusOK, nativeReply("STOP", testutil.Yes))
			filtered, err := googleFilter(t, server.URL, "gemini", tc.model, func(f *filters.LLMFilter) {
				f.ReasoningEffort = tc.effort
				f.Google.Project = "my-project"
			})
			if err != nil || filtered {
				t.Fatal(filtered, err)
			}
			got := asked(server)[0]
			name := tc.model[strings.LastIndex(tc.model, "/")+1:]
			if got.Path != "/v1/models/"+name+":generateContent" || got.Header.Get("Authorization") != "Bearer google-token" ||
				got.Header.Get("X-Goog-User-Project") != "my-project" {
				t.Errorf("path %s, headers %v", got.Path, got.Header)
			}
			body := decodeBody(t, got.Body)
			config := body["generationConfig"].(map[string]any)
			thinking, _ := json.Marshal(config["thinkingConfig"])
			_, hasTemp := config["temperature"]
			if string(thinking) != tc.thinking || hasTemp != tc.hasTemp {
				t.Errorf("thinking %s, temperature %v", thinking, config["temperature"])
			}
			if config["responseMimeType"] != "application/json" || config["responseJsonSchema"] == nil ||
				config["maxOutputTokens"] != 512.0 || body["systemInstruction"] == nil ||
				!strings.Contains(got.Body, "MADE UP MESSAGE") {
				t.Errorf("body %s", got.Body)
			}
		})
	}
}

func TestGeminiNativeReplies(t *testing.T) {
	for name, tc := range map[string]struct {
		reply, want string
	}{
		"cut off": {nativeReply("MAX_TOKENS", "{"), "cut off"},
		"safety":  {nativeReply("SAFETY", ""), "refused"},
		"blocked": {`{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT"}}`, "refused"},
		"empty":   {`{}`, "not a generateContent response"},
		"no JSON": {`CANARY`, "not a generateContent response"},
	} {
		server := fakeGemini(t, http.StatusOK, tc.reply)
		_, err := googleFilter(t, server.URL, "gemini", "gemini-2.5-flash", nil)
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "CANARY") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Google says how long to wait in the body of a 429, which may be a list.
func TestGoogleRetryDelay(t *testing.T) {
	const detail = `{"error":{"code":429,"message":"CANARY","details":[{"@type":"type.googleapis.com/google.rpc.QuotaFailure"},` +
		`{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"90.5s"}]}}`
	for name, reply := range map[string]string{"one": detail, "list": "[" + detail + "]"} {
		for _, provider := range []string{"gemini", "vertex"} {
			server := fakeGemini(t, http.StatusTooManyRequests, reply)
			_, err := googleFilter(t, server.URL, provider, "gemini-2.5-flash", nil)
			var status *core.StatusError
			if !errors.As(err, &status) || status.RetryAfter != 90500*time.Millisecond || strings.Contains(err.Error(), "CANARY") {
				t.Errorf("%s %s: %v", name, provider, err)
			}
			// Longer than the call may take, so it is not sent again.
			if n := len(asked(server)); n != 1 {
				t.Errorf("%s %s: %d requests", name, provider, n)
			}
		}
	}
}

func TestGoogleForbiddenNamesTheRole(t *testing.T) {
	for provider, role := range map[string]string{"vertex": "roles/aiplatform.user", "gemini": "roles/serviceusage.serviceUsageConsumer"} {
		server := fakeGemini(t, http.StatusForbidden, "CANARY")
		_, err := googleFilter(t, server.URL, provider, "gemini-2.5-flash", nil)
		if err == nil || !strings.Contains(err.Error(), role) || strings.Contains(err.Error(), "CANARY") {
			t.Errorf("%s: %v", provider, err)
		}
	}
}

// The address of Vertex AI comes from the project and location, and is known to
// be elsewhere.
func TestVertexAddress(t *testing.T) {
	noGoogle(t, "http://127.0.0.1:1")
	for _, tc := range []struct{ location, host string }{
		{"", "aiplatform.googleapis.com/v1/projects/my-project/locations/global/"},
		{"global", "aiplatform.googleapis.com/v1/projects/my-project/locations/global/"},
		{"us", "aiplatform.us.rep.googleapis.com/v1/projects/my-project/locations/us/"},
		{"eu", "aiplatform.eu.rep.googleapis.com/v1/projects/my-project/locations/eu/"},
		{"europe-west4", "europe-west4-aiplatform.googleapis.com/v1/projects/my-project/locations/europe-west4/"},
	} {
		e := core.LLMEndpoint{Provider: "vertex", Model: "gemini-2.5-flash", UserPrompt: "x", Google: core.LLMGoogle{Project: "my-project", Location: tc.location}}
		if got, want := core.BaseURL(e), "https://"+tc.host+"endpoints/openapi"; got != want || !e.Set() {
			t.Errorf("%q: %s", tc.location, got)
		}
		info := e.EndpointInfo("LLM")
		if len(info.Problems) != 1 || !strings.Contains(info.Problems[0].Error(), "MessageTextLeavesThisMachine") ||
			strings.Join(info.Required, " ") != "Model UserPrompt" {
			t.Errorf("%q: %v, %v", tc.location, info.Problems, info.Required)
		}
	}
}

func TestVertexProject(t *testing.T) {
	server := fakeGemini(t, http.StatusOK, "")
	e := core.LLMEndpoint{Provider: "vertex", Model: "m", UserPrompt: "x"}
	project := func(want string) {
		t.Helper()
		if got := core.BaseURL(e); !strings.Contains(got, "/projects/"+want+"/") {
			t.Errorf("want %q: %s", want, got)
		}
	}
	// Nothing is asked over the network for a config to be checked.
	project("project-of-the-credentials")
	if len(server.All()) != 0 {
		t.Error("asked the metadata server")
	}
	if got := core.WireURL(e); !strings.Contains(got, "/projects/metadata-project/") {
		t.Error(got)
	}
	path := filepath.Join(t.TempDir(), "user.json")
	if err := os.WriteFile(path, []byte(`{"type":"authorized_user","quota_project_id":"file-project"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.Google.CredentialsFile = path
	// A config check does not open the file.
	if got := core.BaseURL(e); strings.Contains(got, "file-project") || strings.Contains(got, "/projects//") {
		t.Error(got)
	}
	if got := core.WireURL(e); !strings.Contains(got, "/projects/file-project/") {
		t.Error(got)
	}
	t.Setenv("GOOGLE_CLOUD_PROJECT", "env-project")
	project("env-project")
	e.Google.Project = "set-project"
	project("set-project")
	// Nothing that could change the address is put in it.
	e.Google.Project = ""
	t.Setenv("GOOGLE_CLOUD_PROJECT", "x/../../evil?")
	project("")
}

func TestGoogleSettingProblems(t *testing.T) {
	noGoogle(t, "http://127.0.0.1:1")
	for name, tc := range map[string]struct {
		e    core.LLMEndpoint
		want string
	}{
		"adc elsewhere":   {core.LLMEndpoint{Provider: "openai", Auth: "adc"}, "vertex or gemini"},
		"adc and a key":   {core.LLMEndpoint{Provider: "vertex", Auth: "adc", APIKey: "CANARY"}, "no APIKey"},
		"project":         {core.LLMEndpoint{Provider: "vertex", Google: core.LLMGoogle{Project: "CANARY/x"}}, "Google.Project"},
		"location":        {core.LLMEndpoint{Provider: "vertex", Google: core.LLMGoogle{Location: "CANARY.example/"}}, "Google.Location"},
		"service account": {core.LLMEndpoint{Provider: "gemini", Auth: "adc", Google: core.LLMGoogle{ImpersonateServiceAccount: "CANARY"}}, "ImpersonateServiceAccount"},
		"file on a share": {core.LLMEndpoint{Provider: "vertex", Google: core.LLMGoogle{CredentialsFile: `\\CANARY.invalid\key.json`}}, "Google.CredentialsFile"},
		"vertex messages": {core.LLMEndpoint{Provider: "vertex", API: "messages"}, "remove API"},
		"good": {core.LLMEndpoint{Provider: "vertex", Google: core.LLMGoogle{
			Project: "example.com:my-project", Location: "us-central1", ImpersonateServiceAccount: "a@b.iam.gserviceaccount.com",
		}}, ""},
	} {
		tc.e.Model, tc.e.UserPrompt, tc.e.MessageTextLeavesThisMachine = "m", "x", true
		problems := errors.Join(tc.e.EndpointInfo("LLM").Problems...)
		switch {
		case tc.want == "" && problems != nil:
			t.Errorf("%s: %v", name, problems)
		case tc.want != "" && (problems == nil || !strings.Contains(problems.Error(), tc.want) || strings.Contains(problems.Error(), "CANARY")):
			t.Errorf("%s: %v", name, problems)
		}
	}
}

// API, when set, is the API spoken, with Google credentials too.
func TestGeminiAPISetting(t *testing.T) {
	for api, want := range map[string]string{"": ":generateContent", "chat": "/chat/completions"} {
		e := core.LLMEndpoint{Provider: "gemini", Auth: "adc", API: api, Model: "gemini-2.5-flash"}
		if got := core.WireURL(e); !strings.HasSuffix(got, want) {
			t.Errorf("API %q: %s", api, got)
		}
	}
}

// A Google token opens much, so it goes nowhere but to Google or this machine.
func TestGoogleTokenIsNotSentElsewhere(t *testing.T) {
	server := fakeGemini(t, http.StatusOK, "")
	for _, address := range []string{"https://CANARY.example/v1", "http://aiplatform.googleapis.com/v1", "http://192.168.1.2/v1"} {
		e := core.LLMEndpoint{
			Provider: "vertex", Model: "gemini-2.5-flash", URL: address, Auth: "adc", MessageTextLeavesThisMachine: true,
		}
		err := core.TestLLMEndpoint(context.Background(), e)
		if err == nil || !strings.Contains(err.Error(), "only sent to") {
			t.Errorf("%s: %v", address, err)
		}
	}
	if len(server.All()) != 0 {
		t.Error("a token was asked for")
	}
}

func TestTestGoogleEndpoint(t *testing.T) {
	server := fakeGemini(t, http.StatusOK, nativeReply("STOP", `{"ok": true}`))
	e := core.LLMEndpoint{Provider: "gemini", Model: "gemini-2.5-flash", URL: server.URL + "/v1beta", Auth: "adc"}
	if err := core.TestLLMEndpoint(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	e = core.LLMEndpoint{Provider: "vertex", Model: "m", Auth: "adc", URL: server.URL + "/v1/projects//locations/global"}
	if err := core.TestLLMEndpoint(context.Background(), e); err == nil || !strings.Contains(err.Error(), "Google.Project") {
		t.Error(err)
	}
}
