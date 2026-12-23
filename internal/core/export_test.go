package core

import (
	"net/http"
	neturl "net/url"
)

// SetRestrictFile replaces what CreatePrivateFile does to restrict the file, and
// returns the function that puts it back.
func SetRestrictFile(f func(string) error) (restore func()) {
	old := restrictFile
	restrictFile = f
	return func() { restrictFile = old }
}

// ErrNoPermissions is what a file system without permissions answers.
var ErrNoPermissions = errNoPermissions

// SetProviderURL points a provider somewhere else, and returns the function that
// puts it back.
func SetProviderURL(name, url string) (restore func()) {
	old := llmProviders[name]
	changed := old
	changed.url = url
	llmProviders[name] = changed
	// A sign-in's made-up token may follow it there.
	host := signInTestHost
	if u, err := neturl.Parse(url); err == nil {
		signInTestHost = u.Host
	}
	return func() { llmProviders[name], signInTestHost = old, host }
}

// SignInSends signs a request to address as the endpoint's sign-in would.
func SignInSends(e LLMEndpoint, address string) (http.Header, error) {
	auth, err := newAuthorizer(e, newLLMClient(true))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, address, nil)
	if err != nil {
		return nil, err
	}
	err = auth.Authorize(req.Context(), req, nil)
	return req.Header, err
}

// ResponsesReply reads a streamed reply of the Responses API.
func ResponsesReply(stream string) (text string, tokens int64, cutOff, refused bool, err error) {
	reply, err := chatGPTResponses{}.parse([]byte(stream))
	return reply.text, reply.tokens, reply.cutOff, reply.refused, err
}

// Settle counts a reservation whose request failed with err.
func Settle(r *reservation, err error) { r.settle(0, err) }
