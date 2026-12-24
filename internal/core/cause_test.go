package core_test

import (
	"cmp"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"syscall"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

type timeoutError struct{}

func (timeoutError) Error() string   { return "made-up timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// Each made-up error is told by its type or its status, never by its words.
func TestCauseOf(t *testing.T) {
	dial := &url.Error{Op: "Post", URL: "http://models.example.test/v1", Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}}
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"no error":                  {nil, ""},
		"refused connection":        {dial, core.CauseUnreachable},
		"name does not resolve":     {&url.Error{Op: "Post", URL: "http://models.example.test", Err: &net.DNSError{Err: "made up", Name: "models.example.test", IsNotFound: true}}, core.CauseUnreachable},
		"certificate":               {fmt.Errorf("Post: %w", x509.UnknownAuthorityError{}), core.CauseUnreachable},
		"connection reset":          {&net.OpError{Op: "read", Err: syscall.ECONNRESET}, core.CauseUnreachable},
		"deadline":                  {fmt.Errorf("Post: %w", context.DeadlineExceeded), core.CauseTimeout},
		"a network timeout":         {&url.Error{Op: "Post", Err: timeoutError{}}, core.CauseTimeout},
		"a dial that timed out":     {&net.OpError{Op: "dial", Err: timeoutError{}}, core.CauseTimeout},
		"401":                       {&core.StatusError{Method: "POST", Host: "a.example.test", Code: 401}, core.CauseRefused},
		"403 with a hint":           {fmt.Errorf("%w: check the owner", &core.StatusError{Method: "POST", Host: "a.example.test", Code: 403}), core.CauseRefused},
		"404 alone":                 {&core.StatusError{Method: "POST", Host: "a.example.test", Code: 404}, ""},
		"500":                       {&core.StatusError{Method: "POST", Host: "a.example.test", Code: 500}, ""},
		"not signed in":             {fmt.Errorf("unable to sign in: %w", fmt.Errorf("%w: run it", llmauth.ErrNotSignedIn)), core.CauseSignIn},
		"private address":           {fmt.Errorf("Post: %w", core.ErrBlockedAddress), core.CausePrivate},
		"leaves the machine":        {core.ErrLeavesMachine, core.CauseLeaves},
		"a dial that was cancelled": {&net.OpError{Op: "dial", Err: context.Canceled}, ""},
		"an unknown error":          {errors.New("dial tcp: this text names a cause but the error is not one"), ""},
		"a word that says 401":      {errors.New("the reply said 401 unauthorized"), ""},
		"a cause set where made":    {core.WithCause(errors.New("made up"), core.CauseModel), core.CauseModel},
	} {
		t.Run(name, func(t *testing.T) {
			if got := core.CauseOf(tc.err); got != tc.want {
				t.Errorf("CauseOf(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

// The line of an error is what it was before a cause was set on it.
func TestWithCauseKeepsTheLine(t *testing.T) {
	inner := errors.New("made up: line")
	err := core.WithCause(inner, core.CauseModel)
	if err.Error() != inner.Error() || !errors.Is(err, inner) {
		t.Errorf("%q", err)
	}
	if core.WithCause(nil, core.CauseModel) != nil {
		t.Error("a cause on no error is an error")
	}
}

// A send try carries the cause, and a webhook that cannot be reached says what a model that cannot be reached says.
func TestTryOfCarriesTheCause(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	address := dead.URL
	dead.Close()
	req, err := http.NewRequest(http.MethodPost, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, callErr := http.DefaultClient.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if try := core.TryOf(time.Now(), 0, core.RedactError(callErr)); try.Cause != core.CauseUnreachable || try.Error == "" {
		t.Errorf("%+v", try)
	}
	if try := core.TryOf(time.Now(), 0, &core.StatusError{Method: "POST", Host: "h.example.test", Code: 403}); try.Cause != core.CauseRefused {
		t.Errorf("%+v", try)
	}
	if try := core.TryOf(time.Now(), 0, errors.New("made up")); try.Cause != "" {
		t.Errorf("%+v", try)
	}
	if try := core.TryOf(time.Now(), 0, nil); try.Cause != "" {
		t.Errorf("%+v", try)
	}
}

// A model's own 404 is a cause only when the service says the model is unknown: a wrong base path answers 404 too.
func TestModelTestCauseOf404(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want string
		// Unset means made-up-model.
		model string
	}{
		"the reply names the model":       {body: `{"error":{"message":"The model made-up-model does not exist"}}`, want: core.CauseModel},
		"the name after models":           {body: `{"error":{"code":404,"message":"models/made-up-model is not found for API version v1main, or is not supported for generateContent.","status":"NOT_FOUND"}}`, want: core.CauseModel},
		"a list of one error":             {body: `[{"error":{"code":404,"message":"models/made-up-model is not found for API version v1main","status":"NOT_FOUND"}}]`, want: core.CauseModel},
		"an error that is text":           {body: `{"code":"not-found","error":"The model made-up-model does not exist or your team made-up does not have access to it."}`, want: core.CauseModel},
		"a publisher's model":             {body: "{\"error\":{\"code\":404,\"message\":\"Publisher Model `projects/p/locations/l/publishers/google/models/made-up-model` was not found\"}}", want: core.CauseModel, model: "google/made-up-model"},
		"the name at the end":             {body: `{"error":{"message":"not found: models/made-up-model"}}`, want: core.CauseModel},
		"another model after models":      {body: `{"error":{"message":"models/made-up-model-2 is not found"}}`},
		"the service's own code":          {body: `{"error":{"code":"model_not_found"}}`, want: core.CauseModel},
		"a page that is not found":        {body: `<html>not found</html>`},
		"a short name in a path":          {body: `{"error":{"message":"Not found: /v1/o1/chat"}}`},
		"the name after models in a path": {body: `{"error":{"message":"Not found: /v1beta/models/made-up-model:generateContent"}}`},
		"the name in the raw text":        {body: `{"error":{"message":"Resource not found"},"path":"/made-up-model"}`},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.LLMEnv(t, core.LLMSettings{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(server.Close)
			err := core.TestLLMEndpoint(context.Background(), core.LLMEndpoint{URL: server.URL, Model: cmp.Or(tc.model, "made-up-model"), MessageTextLeavesThisMachine: true})
			if err == nil {
				t.Fatal("no error")
			}
			if got := core.CauseOf(err); got != tc.want {
				t.Errorf("%v: cause %q, want %q", err, got, tc.want)
			}
		})
	}
}

// The same on the sign-in wire, which streams.
func TestChatGPTModelNotFound(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	signedIn(t, chatGPTSignedIn)
	server := testutil.NewFakeServer(t)
	server.Respond = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"code":"model_not_found"}}`)
	}
	t.Cleanup(core.SetProviderURL("openai", server.URL))
	err := core.TestLLMEndpoint(context.Background(), chatGPTEndpoint())
	if got := core.CauseOf(err); got != core.CauseModel {
		t.Errorf("%v: cause %q", err, got)
	}
}
