package core_test

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// -llm-test waits for the renewal it started, also when it is given up on: the old
// refresh token is spent, so the new one has to reach the file. That a run does so is
// in TestStopWaitsForASlowRenewal.
func TestLLMTestWaitsForARenewal(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	signedIn(t, strings.Replace(chatGPTSignedIn, "2100-", "1999-", 1))
	ctx, giveUp := context.WithCancel(t.Context())
	returned := make(chan struct{})
	// Its client dials by itself, so this is a real server.
	tokens := testutil.NewFakeServer(t)
	tokens.Respond = func(w http.ResponseWriter, _ *http.Request) {
		giveUp()
		// A test that did not wait has the time to return first.
		select {
		case <-returned:
		case <-time.After(200 * time.Millisecond):
		}
		_, _ = io.WriteString(w, `{"access_token":"made-up-next-access","refresh_token":"made-up-next-refresh","expires_in":3600}`)
	}
	old := core.SignInEndpoints
	core.SignInEndpoints.ChatGPTToken = tokens.URL
	t.Cleanup(func() { core.SignInEndpoints = old })
	e := chatGPTEndpoint()
	e.UserPrompt = "made-up"
	err := core.TestLLMEndpoint(ctx, e)
	raw, readErr := os.ReadFile(filepath.Join(filepath.Dir(core.ConfigFilePath), core.SignInFile))
	close(returned)
	if err == nil {
		t.Fatal("answered")
	}
	if readErr != nil || !strings.Contains(string(raw), "made-up-next-refresh") {
		t.Errorf("the test ended before the renewal did (%v)", readErr)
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
