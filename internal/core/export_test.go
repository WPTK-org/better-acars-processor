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
	newIdentityClient = func(bool) *http.Client { return &http.Client{Transport: transport} }
	return func() { newIdentityClient = old }
}

// NewIdentityClient is the client that asks for Entra ID tokens, for a
// sign-in that may use the platform's own endpoint or not.
func NewIdentityClient(platform bool) *http.Client { return newIdentityClient(platform) }

// RecordIdentityClients calls record with what each identity client is made
// for, and returns the function that stops it.
func RecordIdentityClients(record func(platform bool)) (restore func()) {
	old := newIdentityClient
	newIdentityClient = func(platform bool) *http.Client {
		record(platform)
		return old(platform)
	}
	return func() { newIdentityClient = old }
}

// AzureTakesToken is whether an Entra ID token may be sent to u.
func AzureTakesToken(u *url.URL) bool { return azureTakesToken(u) }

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
