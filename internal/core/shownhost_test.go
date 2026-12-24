package core_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// A password with a / ? or # in it ends the host of its address early. What is
// read as the host then is part of the login, and is in no error.
func TestNoPartOfALoginIsInAnError(t *testing.T) {
	for name, address := range map[string]string{
		"password with a slash":         "https://madeup:1234/rest@hooks.invalid/x",
		"password with a question mark": "https://madeup:1234?rest@hooks.invalid/x",
		"password with a hash":          "https://madeup:1234#rest@hooks.invalid/x",
		"token as the user":             "https://madeup+1/token==@hooks.invalid/x",
	} {
		reason := &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "madeup"}}
		err := core.RedactError(&url.Error{Op: "Post", URL: address, Err: reason})
		if text := err.Error(); strings.Contains(text, "madeup") || strings.Contains(text, "1234") || !strings.HasPrefix(text, "Post (unreadable URL): ") {
			t.Errorf("%s: %s", name, text)
		}
		var dns *net.DNSError
		if !errors.As(err, &dns) || core.CauseOf(err) != core.CauseUnreachable {
			t.Errorf("%s: the cause is lost: %q", name, core.CauseOf(err))
		}
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		if got := core.ShownHost(u); got != "" {
			t.Errorf("%s: host %q", name, got)
		}
	}
	for address, want := range map[string]string{
		"https://hooks.invalid:8443/x?y#z":                 "hooks.invalid:8443",
		"https://madeup:pass@hooks.invalid/x":              "hooks.invalid",
		"https://madeup:1234%2Frest@hooks.invalid/x":       "hooks.invalid",
		"https://hooks.invalid/rooms/%40made-up?a=%40#%40": "hooks.invalid",
	} {
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		if got := core.ShownHost(u); got != want {
			t.Errorf("%s: host %q, want %q", address, got, want)
		}
	}
}

// The same for a reply that refuses the request.
func TestRefusalNamesNoPartOfALogin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	t.Cleanup(server.Close)
	for path, want := range map[string]string{"/x": strings.TrimPrefix(server.URL, "http://"), "/rest@hooks.invalid": "(unreadable URL)"} {
		req, err := core.NewRequest(http.MethodPost, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = core.DoRequest(req, 100)
		if text := "POST " + want + ": status 403 Forbidden"; err == nil || err.Error() != text {
			t.Errorf("%s: error %v, want %s", path, err, text)
		}
	}
}

// The answer of the model test goes to the page.
func TestModelTestNamesNoPartOfALogin(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	err := core.TestLLMEndpoint(context.Background(), core.LLMEndpoint{URL: "http://127.0.0.1:1/rest@hooks.invalid/v1", Model: "made-up", MessageTextLeavesThisMachine: true})
	if err == nil || strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("error %v", err)
	}
}
