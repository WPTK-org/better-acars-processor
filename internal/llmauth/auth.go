// Package llmauth signs the requests made to a language model service. It
// imports nothing else from this program. No error of it repeats a key, a
// token or a path.
package llmauth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode"
)

// ErrNotSignedIn is a sign-in that is not there or has ended. The errors that
// say so wrap it, so a caller can tell them without reading their words.
var ErrNotSignedIn = errors.New("not signed in")

// Authorizer adds to a request what shows who is asking.
type Authorizer interface {
	// Authorize signs req, whose body is body.
	Authorize(ctx context.Context, req *http.Request, body []byte) error
	// Invalidate drops what is kept of what was sent, after the service refused
	// the request with the headers sent.
	Invalidate(sent http.Header)
}

// TokenSource gives the key or token sent in a header.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
	Invalidate(refused string)
}

// Waiter is a TokenSource or Authorizer with work under way that a stop waits
// for.
type Waiter interface{ Wait(ctx context.Context) }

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

func (h header) Invalidate(sent http.Header) {
	token := sent.Get(string(h.name))
	if h.name == Bearer {
		token = strings.TrimPrefix(token, "Bearer ")
	}
	h.source.Invalidate(token)
}

func (h header) Wait(ctx context.Context) {
	if w, ok := h.source.(Waiter); ok {
		w.Wait(ctx)
	}
}

// None signs nothing, for a service that asks for no key.
type None struct{}

func (None) Authorize(context.Context, *http.Request, []byte) error { return nil }
func (None) Invalidate(http.Header)                                 {}

// Key is a key that does not change.
type Key string

// Token refuses a key that no header can hold, without repeating it.
func (k Key) Token(context.Context) (string, error) {
	if strings.ContainsFunc(string(k), unicode.IsControl) {
		return "", errors.New("the APIKey holds a control character, such as a line break")
	}
	return string(k), nil
}

func (Key) Invalidate(string) {}
