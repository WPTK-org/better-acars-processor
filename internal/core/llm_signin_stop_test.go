package core_test

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// A renewal has its own time at a stop, which is longer than that of a file that
// does not close: the refresh token it spends works once, and the new one has to
// reach the file.
func TestStopWaitsForASlowRenewal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := testutil.LLMEnv(t, core.LLMSettings{})
		signedIn(t, strings.Replace(chatGPTSignedIn, "2100-", "1999-", 1))
		// No server, as the clock of this test would wait for its connection.
		core.LLMStateOf(store).UseClient(&http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != core.SignInEndpoints.ChatGPTToken {
				t.Errorf("asked %s", r.URL)
			}
			time.Sleep(14 * time.Second)
			return &http.Response{StatusCode: http.StatusOK, Request: r, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(
				`{"access_token":"made-up-next-access","refresh_token":"made-up-next-refresh","expires_in":3600}`))}, nil
		})})
		e := chatGPTEndpoint()
		e.Timeout, e.UserPrompt = 1, "made-up"
		if _, err := core.LLMStateOf(store).Call(e, []byte("{}"), 1); err == nil {
			t.Fatal("answered")
		}
		store.Close()
		raw, err := os.ReadFile(filepath.Join(filepath.Dir(core.ConfigFilePath), core.SignInFile))
		if err != nil || !strings.Contains(string(raw), "made-up-next-refresh") {
			t.Errorf("the run ended before the renewal did (%v)", err)
		}
		// What was not waited for ends, too, before the clock of this test stops.
		time.Sleep(time.Minute)
	})
}
