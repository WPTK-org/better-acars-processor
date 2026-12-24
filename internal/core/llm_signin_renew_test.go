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

// A stop waits for the renewal a call started and gave up on: the old refresh
// token is spent, so the new one has to reach the file.
func TestStopWaitsForARenewal(t *testing.T) {
	const reply = `{"access_token":"made-up-next-access","refresh_token":"made-up-next-refresh","expires_in":3600}`
	kept := func() bool {
		raw, err := os.ReadFile(filepath.Join(filepath.Dir(core.ConfigFilePath), core.SignInFile))
		return err == nil && strings.Contains(string(raw), "made-up-next-refresh")
	}
	runOut := strings.Replace(chatGPTSignedIn, "2100-", "1999-", 1)
	tokensAt := func(t *testing.T, address string) {
		old := core.SignInEndpoints
		core.SignInEndpoints.ChatGPTToken = address
		t.Cleanup(func() { core.SignInEndpoints = old })
	}
	e := chatGPTEndpoint()
	e.UserPrompt = "made-up"

	t.Run("a run", func(t *testing.T) {
		testutil.Bubble(t, func(t *testing.T) {
			store := testutil.LLMEnv(t, core.LLMSettings{})
			signedIn(t, runOut)
			tokens := testutil.NewBubbleServer(t)
			// The call waits 10 seconds, and the stop CancelGrace after it.
			tokens.Respond = func(w http.ResponseWriter, _ *http.Request) {
				time.Sleep(12 * time.Second)
				_, _ = io.WriteString(w, reply)
			}
			tokensAt(t, tokens.URL)
			core.LLMStateOf(store).UseClient(tokens.Client())
			if _, err := core.LLMStateOf(store).Call(e, []byte("{}"), 1); err == nil {
				t.Fatal("answered")
			}
			store.Close()
			if !kept() {
				t.Error("the run ended before the renewal did")
			}
		})
	})
	// Its client dials by itself, so this one has a real server.
	t.Run("-llm-test", func(t *testing.T) {
		signedIn(t, runOut)
		ctx, giveUp := context.WithCancel(t.Context())
		returned := make(chan struct{})
		tokens := testutil.NewFakeServer(t)
		tokens.Respond = func(w http.ResponseWriter, _ *http.Request) {
			giveUp()
			// A test that did not wait has the time to return first.
			select {
			case <-returned:
			case <-time.After(200 * time.Millisecond):
			}
			_, _ = io.WriteString(w, reply)
		}
		tokensAt(t, tokens.URL)
		err := core.TestLLMEndpoint(ctx, e)
		early := !kept()
		close(returned)
		if err == nil {
			t.Fatal("answered")
		}
		if early {
			t.Error("the test ended before the renewal did")
		}
	})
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
