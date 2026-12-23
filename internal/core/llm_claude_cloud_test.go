package core_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestClaudeCloudAddresses(t *testing.T) {
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	foundry := "https://my-resource.services.ai.azure.com/anthropic/v1/messages"
	azure := func(url, model, api string) core.LLMEndpoint {
		return core.LLMEndpoint{Provider: "azure", URL: url, Model: model, API: api}
	}
	vertex := func(model, location string) core.LLMEndpoint {
		return core.LLMEndpoint{Provider: "vertex", Model: model, Google: core.LLMGoogle{Project: "my-project", Location: location}}
	}
	const inProject = "/v1/projects/my-project/locations/"
	const sonnet = "/publishers/anthropic/models/claude-sonnet-5-6:rawPredict"
	named := azure("", "my-deployment", "messages")
	named.Azure.ResourceName = "my-resource"
	for name, tc := range map[string]struct {
		e    core.LLMEndpoint
		want string
	}{
		"resource name":  {named, foundry},
		"endpoint":       {azure("https://my-resource.services.ai.azure.com", "claude-sonnet-5-6", ""), foundry},
		"base":           {azure("https://my-resource.services.ai.azure.com/anthropic/", "claude-sonnet-5-6", ""), foundry},
		"target URI":     {azure(foundry, "claude-sonnet-5-6", ""), foundry},
		"project":        {azure("https://my-resource.services.ai.azure.com/api/projects/p", "claude-sonnet-5-6", ""), foundry},
		"project v1":     {azure("https://my-resource.services.ai.azure.com/api/projects/p/openai/v1", "claude-sonnet-5-6", ""), foundry},
		"project chat":   {azure("https://my-resource.services.ai.azure.com/api/projects/p/openai/v1/chat/completions", "claude-sonnet-5-6", ""), foundry},
		"OpenAI base":    {azure("https://my-resource.services.ai.azure.com/openai/v1", "claude-sonnet-5-6", ""), foundry},
		"gateway":        {azure("https://gateway.example/claude/v1", "claude-sonnet-5-6", ""), "https://gateway.example/claude/v1/messages"},
		"chat by choice": {azure("https://my-resource.openai.azure.com", "claude-sonnet-5-6", "chat"), "https://my-resource.openai.azure.com/openai/v1/chat/completions"},
		"global":         {vertex("claude-sonnet-5-6", ""), "https://aiplatform.googleapis.com" + inProject + "global" + sonnet},
		"us":             {vertex("anthropic/claude-sonnet-5-6", "us"), "https://aiplatform.us.rep.googleapis.com" + inProject + "us" + sonnet},
		"region": {
			vertex("claude-haiku-4-5@20251001", "us-east5"),
			"https://us-east5-aiplatform.googleapis.com" + inProject + "us-east5/publishers/anthropic/models/claude-haiku-4-5@20251001:rawPredict",
		},
	} {
		if got := core.WireURL(tc.e); got != tc.want {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestClaudeCloudSettingProblems(t *testing.T) {
	gov := core.LLMEndpoint{Provider: "azure", Model: "claude-sonnet-5-6", Azure: core.LLMAzure{ResourceName: "r", Cloud: "usgovernment"}}
	for name, tc := range map[string]struct {
		e    core.LLMEndpoint
		want string
	}{
		"government cloud": {gov, "public Azure cloud"},
		"chat on Vertex":   {core.LLMEndpoint{Provider: "vertex", Model: "claude-sonnet-5-6", API: "chat"}, "remove API"},
		"not Claude":       {core.LLMEndpoint{Provider: "vertex", Model: "gemini-2.5-flash", API: "messages"}, "Claude model's id"},
		"a path as model":  {core.LLMEndpoint{Provider: "vertex", Model: "claude-x/../CANARY"}, "Claude model's id"},
		"good":             {core.LLMEndpoint{Provider: "vertex", Model: "anthropic/claude-sonnet-5-6", API: "messages"}, ""},
	} {
		tc.e.UserPrompt, tc.e.MessageTextLeavesThisMachine = "x", true
		problems := errors.Join(tc.e.EndpointInfo("LLM").Problems...)
		switch {
		case tc.want == "" && problems != nil:
			t.Errorf("%s: %v", name, problems)
		case tc.want != "" && (problems == nil || !strings.Contains(problems.Error(), tc.want) || strings.Contains(problems.Error(), "CANARY")):
			t.Errorf("%s: %v", name, problems)
		}
	}
}

func TestVertexClaudeRequest(t *testing.T) {
	server := fakeGemini(t, http.StatusOK, messagesReply(testutil.Yes, "end_turn"))
	for _, key := range []string{"", "made-up-access-token"} {
		if _, err := googleFilter(t, server.URL, "vertex", "claude-sonnet-5-6", func(f *filters.LLMFilter) {
			f.Auth, f.APIKey, f.ReasoningEffort, f.Temperature = "", key, "low", new(0.5)
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i, token := range []string{"google-token", "made-up-access-token"} {
		got := asked(server)[i]
		if got.Path != "/v1/publishers/anthropic/models/claude-sonnet-5-6:rawPredict" || got.Header.Get("Authorization") != "Bearer "+token ||
			got.Header.Get("X-Api-Key") != "" || got.Header.Get("Anthropic-Version") != "" {
			t.Errorf("path %s, headers %v", got.Path, got.Header)
		}
		body := decodeBody(t, got.Body)
		output, _ := body["output_config"].(map[string]any)
		_, hasModel := body["model"]
		_, hasTemp := body["temperature"]
		if body["anthropic_version"] != "vertex-2023-10-16" || hasModel || hasTemp || output["effort"] != "low" || output["format"] == nil {
			t.Error(got.Body)
		}
	}
}

func TestFoundryClaudeRequest(t *testing.T) {
	for _, auth := range []string{"apikey", "azure-secret"} {
		t.Run(auth, func(t *testing.T) {
			e := core.LLMEndpoint{Provider: "azure", Model: "claude-sonnet-5-6", APIKey: "made-up-key"}
			want := [2]string{"made-up-key", ""}
			if auth == "azure-secret" {
				newEntra(t)
				e = secretEndpoint("")
				e.Provider, e.Model = "azure", "claude-sonnet-5-6"
				want = [2]string{"", "Bearer made-up-token"}
			}
			testutil.LLMEnv(t, core.LLMSettings{})
			model := testutil.NewFakeServer(t)
			model.Respond = func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, messagesReply(`{"ok": true}`, "end_turn"))
			}
			e.URL = model.URL
			t.Cleanup(core.SetTokenHost(strings.TrimPrefix(model.URL, "http://")))
			if err := core.TestLLMEndpoint(context.Background(), e); err != nil {
				t.Fatal(err)
			}
			got := model.All()[0]
			if got.Path != "/anthropic/v1/messages" || got.Header.Get("Anthropic-Version") != "2026-10-21" ||
				got.Header.Get("X-Api-Key") != want[0] || got.Header.Get("Authorization") != want[1] {
				t.Errorf("path %s, headers %v", got.Path, got.Header)
			}
			if body := decodeBody(t, got.Body); body["model"] != "claude-sonnet-5-6" || body["anthropic_version"] != nil {
				t.Error(got.Body)
			}
		})
	}
}

func TestClaudeCloudHints(t *testing.T) {
	for provider, want := range map[string]string{"azure": "Foundry User or Cognitive Services User", "vertex": "Model Garden"} {
		server := fakeGemini(t, http.StatusForbidden, "CANARY")
		testutil.LLMEnv(t, core.LLMSettings{})
		e := core.LLMEndpoint{Provider: provider, Model: "claude-sonnet-5-6", APIKey: "made-up-key", URL: server.URL}
		err := core.TestLLMEndpoint(context.Background(), e)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "CANARY") {
			t.Errorf("%s: %v", provider, err)
		}
	}
}
