package core

import (
	"net/http"
	"net/url"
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

// SetIdentityTransport sends the requests for Entra ID tokens through
// transport, and returns the function that puts the client back.
func SetIdentityTransport(transport http.RoundTripper) (restore func()) {
	old := newIdentityClient
	newIdentityClient = func() *http.Client { return &http.Client{Transport: transport} }
	return func() { newIdentityClient = old }
}

// NewIdentityClient is the client that asks for Entra ID tokens.
func NewIdentityClient() *http.Client { return newIdentityClient() }

// SetTokenHost lets Entra ID tokens go to host too, a made-up model service.
func SetTokenHost(host string) (restore func()) {
	old := azureTakesToken
	azureTakesToken = func(u *url.URL) bool { return u.Host == host || old(u) }
	return func() { azureTakesToken = old }
}

// BaseURL is the address an endpoint is asked at.
func (e LLMEndpoint) BaseURL() string { return e.baseURL() }

// Settle counts a reservation whose request failed with err.
func Settle(r *reservation, err error) { r.settle(0, err) }
