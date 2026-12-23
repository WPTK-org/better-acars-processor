package core_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// A stop waits for the renewal a call started and gave up on: the old refresh
// token is spent, so the new one has to reach the file.
func TestStopWaitsForARenewal(t *testing.T) {
	store := testutil.LLMEnv(t, core.LLMSettings{})
	signedIn(t, strings.Replace(chatGPTSignedIn, "2100-", "2000-", 1))
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(1500 * time.Millisecond)
		_, _ = w.Write([]byte(`{"access_token":"made-up-next-access","refresh_token":"made-up-next-refresh","expires_in":3600}`))
	}))
	t.Cleanup(tokens.Close)
	endpoints := core.SignInEndpoints
	core.SignInEndpoints.ChatGPTToken = tokens.URL
	t.Cleanup(func() { core.SignInEndpoints = endpoints })
	kept := func() bool {
		raw, err := os.ReadFile(filepath.Join(filepath.Dir(core.ConfigFilePath), core.SignInFile))
		return err == nil && strings.Contains(string(raw), "made-up-next-refresh")
	}

	e := chatGPTEndpoint()
	e.Timeout, e.UserPrompt = 1, "made-up"
	if _, err := core.LLMStateOf(store).Call(e, []byte("{}"), 1); err == nil {
		t.Fatal("answered")
	}
	store.Close()
	if !kept() {
		t.Error("the run ended before the renewal did")
	}

	// The same for -llm-test.
	signedIn(t, strings.Replace(chatGPTSignedIn, "2100-", "2000-", 1))
	if err := core.TestLLMEndpoint(context.Background(), e); err == nil {
		t.Fatal("answered")
	}
	if !kept() {
		t.Error("the test ended before the renewal did")
	}
}

// Tokens a service says it used count, a failure inside its stream or not.
func TestFailedStreamCountsItsTokens(t *testing.T) {
	store := testutil.LLMEnv(t, core.LLMSettings{})
	signedIn(t, chatGPTSignedIn)
	server := testutil.NewFakeServer(t)
	server.Respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`data: {"type":"response.failed","response":{"usage":{"total_tokens":42},` +
			`"error":{"code":"subscription_sharing_usage_unavailable"}}}` + "\n\n"))
	}
	t.Cleanup(core.SetProviderURL("openai", server.URL))
	if _, err := core.LLMStateOf(store).Call(chatGPTEndpoint(), []byte("{}"), 100); err == nil {
		t.Fatal("answered")
	}
	var used core.LLMUsage
	if err := core.DB.First(&used).Error; err != nil || used.Tokens != 42 || used.Requests != 1 {
		t.Errorf("%+v %v", used, err)
	}
}

// Consent is looked at again where the authorizer is made.
func TestSignInWithoutConsentSignsNothing(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	signedIn(t, chatGPTSignedIn)
	e := chatGPTEndpoint()
	e.SignIn.BackgroundUse = false
	if header, err := core.SignInSends(e, "https://api.openai.com/v1"); err == nil || header.Get("Authorization") != "" {
		t.Errorf("signed: %v", err)
	}
}
