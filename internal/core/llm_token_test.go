package core_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// fakeAnt puts a copy of this program on PATH as ant, which prints token (see
// TestMain). The real ant is never run.
func fakeAnt(t *testing.T, token string) {
	t.Helper()
	name := "ant"
	if runtime.GOOS == "windows" {
		name = "ant.exe"
	}
	program, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), program, 0o700); err != nil { //nolint:gosec // a test's program
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("FAKE_ANT", token)
}

// Tokens of ant are kept for the whole program by profile, so each use has one
// of its own.
var antProfiles atomic.Int32

// tokenEndpoints are one endpoint of each sign-in that fetches a token.
func tokenEndpoints(t *testing.T) map[string]core.LLMEndpoint {
	t.Helper()
	jwt := jwtFile(t, "made-up-jwt")
	endpoints := map[string]core.LLMEndpoint{
		"anthropicfederation": {
			Provider:  "anthropic",
			Anthropic: core.LLMAnthropic{FederationRuleID: "r", OrganizationID: "o", IdentityTokenFile: jwt},
		},
		"antcli": {Provider: "anthropic", Anthropic: core.LLMAnthropic{Profile: fmt.Sprintf("p%d", antProfiles.Add(1))}},
		"openaifederation": {
			Provider: "openai",
			OpenAI:   core.LLMOpenAI{IdentityProviderID: "i", ServiceAccountID: "s", SubjectTokenFile: jwt},
		},
	}
	for auth, e := range endpoints {
		e.Auth, e.Model, e.UserPrompt, e.MessageTextLeavesThisMachine = auth, "m", "x", true
		endpoints[auth] = e
	}
	return endpoints
}

// A fetched access token goes to its provider's own API and nowhere else.
func TestTokensGoOnlyToTheProvider(t *testing.T) {
	for auth, e := range tokenEndpoints(t) {
		own, other := "api.anthropic.com", "api.openai.com"
		if e.Provider == "openai" {
			own, other = other, own
		}
		good := []string{"", "https://" + own + "/v1"}
		if e.Provider == "openai" {
			good = append(good, "https://eu.api.openai.com/v1", "https://us.api.openai.com/v1")
		}
		for _, url := range good {
			e.URL = url
			if problems := errors.Join(e.EndpointInfo("LLM").Problems...); problems != nil {
				t.Errorf("%s %q: %v", auth, url, problems)
			}
		}
		for _, url := range []string{
			"http://127.0.0.1:11434/v1", "http://" + own + "/v1", "https://" + other + "/v1",
			"https://" + own + ".invalid/v1", "https://CANARY@" + own + "/v1", "https://" + own + ":8443/v1",
			"https://proxy.invalid/https://" + own, "https://x." + own + "/v1", "//" + own + "/v1",
		} {
			e.URL = url
			problems := errors.Join(e.EndpointInfo("LLM").Problems...)
			if problems == nil || !strings.Contains(problems.Error(), "URL") || strings.Contains(problems.Error(), "CANARY") {
				t.Errorf("%s %q: %v", auth, url, problems)
			}
		}
	}
}

// A step runs though its config has problems only if something went past the
// check, so nothing is asked for or sent then either.
func TestTokenIsNotFetchedForAnotherAddress(t *testing.T) {
	s := testutil.LLMEnv(t, core.LLMSettings{})
	server := testutil.NewFakeServer(t)
	t.Cleanup(core.SetTokenURLs(server.URL))
	fakeAnt(t, "made-up-token")
	for auth, e := range tokenEndpoints(t) {
		f := testutil.LLMFilter(server.URL)
		e.URL, e.UserPrompt = f.URL, f.UserPrompt
		f.LLMEndpoint = e
		if _, _, err := f.Filter(s, testutil.ReceivedMessage()); err == nil || !strings.Contains(err.Error(), "URL") {
			t.Errorf("%s: %v", auth, err)
		}
	}
	if n := len(server.All()); n != 0 {
		t.Errorf("%d requests", n)
	}
}

// Anthropic takes an OAuth token only with its beta header, on either API.
func TestAnthropicTokenBeta(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	id := newIdentity(t)
	fakeAnt(t, "made-up-token")
	token := id.server.Respond
	id.server.Respond = func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/token"):
			token(w, r)
		case strings.HasSuffix(r.URL.Path, "/messages"):
			_, _ = io.WriteString(w, messagesReply(`{"ok": true}`, "end_turn"))
		default:
			_, _ = io.WriteString(w, testutil.ChatReply(`{"ok": true}`, "stop", 1))
		}
	}
	for auth, e := range tokenEndpoints(t) {
		for _, api := range []string{"messages", "chat"} {
			e.URL, e.API = id.server.URL+"/v1", api
			before := len(id.server.All())
			if err := core.TestLLMEndpoint(context.Background(), e); err != nil {
				t.Fatalf("%s %s: %v", auth, api, err)
			}
			all := id.server.All()[before:]
			sent, want := all[len(all)-1], "oauth-2025-04-20"
			if e.Provider != "anthropic" {
				want = ""
			}
			if got := strings.Join(sent.Header.Values("Anthropic-Beta"), ","); got != want {
				t.Errorf("%s %s: anthropic-beta %q", auth, api, got)
			}
		}
	}
	// A key needs none.
	server := answering(t, messagesReply(`{"ok": true}`, "end_turn"))
	e := core.LLMEndpoint{Provider: "anthropic", URL: server.URL + "/v1", Model: "m", APIKey: "made-up-key"}
	if err := core.TestLLMEndpoint(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if got := server.All()[0].Header.Get("Anthropic-Beta"); got != "" {
		t.Errorf("anthropic-beta %q with a key", got)
	}
}

// A refusal of a sign-in points at its own settings, not at a key it has not.
func TestSignInHints(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	id := newIdentity(t)
	fakeAnt(t, "made-up-token")
	endpoints := tokenEndpoints(t)
	endpoints["tokenfile"] = core.LLMEndpoint{Auth: "tokenfile", Model: "m", APIKeyFile: jwtFile(t, "made-up-token")}
	endpoints["none"] = core.LLMEndpoint{Auth: "none", Model: "m"}
	for auth, want := range map[string]string{
		"anthropicfederation": "federation rule", "antcli": "ant auth login", "openaifederation": "mapping",
		"tokenfile": "APIKeyFile", "none": "Auth",
	} {
		for _, status := range []int32{401, 403} {
			e := endpoints[auth]
			e.URL = id.server.URL + "/v1"
			id.status.Store(status)
			err := core.TestLLMEndpoint(context.Background(), e)
			var refused *core.StatusError
			if !errors.As(err, &refused) || !strings.Contains(err.Error(), want) ||
				(auth != "tokenfile" && strings.Contains(err.Error(), "APIKey")) {
				t.Errorf("%s %d: %v", auth, status, err)
			}
		}
	}
}

// Every setting that names a file, however deep, is marked as a path, so the
// GUI treats it as one, and starts at the config file's folder.
func TestLLMFileSettingsArePaths(t *testing.T) {
	var e core.LLMEndpoint
	found := map[string]reflect.Value{}
	var walk func(v reflect.Value, prefix string)
	walk = func(v reflect.Value, prefix string) {
		for field, value := range v.Fields() {
			switch {
			case !field.IsExported():
			case field.Type.Kind() == reflect.Struct:
				walk(value, prefix+field.Name+".")
			case strings.HasSuffix(field.Name, "File"):
				if field.Tag.Get("path") != "true" {
					t.Errorf("%s%s: tag %q", prefix, field.Name, field.Tag)
				}
				value.SetString("f")
				found[prefix+field.Name] = value
			}
		}
	}
	walk(reflect.ValueOf(&e).Elem(), "")
	dir := t.TempDir()
	e.ResolvePaths(dir)
	for _, name := range []string{"APIKeyFile", "Anthropic.IdentityTokenFile", "OpenAI.SubjectTokenFile"} {
		if _, ok := found[name]; !ok {
			t.Errorf("%s was not reached", name)
		}
	}
	for name, value := range found {
		if value.String() != filepath.Join(dir, "f") {
			t.Errorf("%s: %q", name, value.String())
		}
	}
}
