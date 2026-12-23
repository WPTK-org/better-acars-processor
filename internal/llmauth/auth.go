// Package llmauth signs the requests made to a language model service. It
// imports nothing else from this program. No error of it repeats a key, a
// token or a path.
package llmauth

import (
	"context"
	"net/http"
)

// Authorizer adds to a request what shows who is asking.
type Authorizer interface {
	// Authorize signs req, whose body is body.
	Authorize(ctx context.Context, req *http.Request, body []byte) error
	// Invalidate drops anything kept, after the service refused it.
	Invalidate()
}

// TokenSource gives the key or token sent in a header.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
	Invalidate()
}

// Header is the header a key or token is sent in.
type Header string

// Bearer is sent as "Authorization: Bearer TOKEN", the others as they are.
const (
	Bearer      Header = "Authorization"
	APIKey      Header = "api-key"
	XAPIKey     Header = "x-api-key"
	XGoogAPIKey Header = "x-goog-api-key" //nolint:gosec // a header name
)

type header struct {
	name   Header
	source TokenSource
}

// New sends what source gives in the header name.
func New(name Header, source TokenSource) Authorizer { return header{name, source} }

func (h header) Authorize(ctx context.Context, req *http.Request, _ []byte) error {
	token, err := h.source.Token(ctx)
	if err != nil {
		return err
	}
	if h.name == Bearer {
		token = "Bearer " + token
	}
	req.Header.Set(string(h.name), token)
	return nil
}

func (h header) Invalidate() { h.source.Invalidate() }

// None signs nothing, for a service that asks for no key.
type None struct{}

func (None) Authorize(context.Context, *http.Request, []byte) error { return nil }
func (None) Invalidate()                                            {}

// Key is a key that does not change.
type Key string

func (k Key) Token(context.Context) (string, error) { return string(k), nil }
func (Key) Invalidate()                             {}
