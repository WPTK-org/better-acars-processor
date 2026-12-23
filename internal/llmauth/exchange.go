package llmauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Larger than any reply of a token endpoint.
const maxTokenReply = 64 << 10

// Exchange is a token endpoint that takes an identity token, a JWT from the
// user's own identity provider, in a JSON request and gives an access token.
type Exchange struct {
	Client *http.Client
	URL    string
	Header map[string]string
	// The file that holds the identity token, read for every exchange.
	IdentityTokenFile string
	// The body's other fields, and the one that takes the identity token.
	Body     map[string]string
	JWTField string
	// What to check when the exchange is refused.
	Hint string
}

type federated struct {
	Exchange
	cached *Cached
	lock   sync.Mutex
	// The identity token that gave the kept access token.
	used string
}

// NewFederated keeps the access token e gives until shortly before it runs out.
func NewFederated(e Exchange) TokenSource {
	f := &federated{Exchange: e}
	f.cached = NewCached(f.fetch)
	return f
}

func (f *federated) Token(ctx context.Context) (string, error) { return f.cached.Token(ctx) }

// Invalidate keeps the access token while the file holds the identity token it
// came from, if that one may be exchanged only once: there would be nothing to
// replace it with.
func (f *federated) Invalidate(refused string) {
	jwt, err := File(f.IdentityTokenFile).Token(context.Background())
	f.lock.Lock()
	same := err == nil && jwt == f.used && singleUse(jwt)
	f.lock.Unlock()
	if !same {
		f.cached.Invalidate(refused)
	}
}

func (f *federated) fetch(ctx context.Context) (string, time.Duration, error) {
	jwt, err := File(f.IdentityTokenFile).Token(ctx)
	if err != nil {
		return "", 0, fmt.Errorf("cannot use the identity token file: %w", err)
	}
	body := map[string]string{f.JWTField: jwt}
	for name, value := range f.Body {
		body[name] = value
	}
	sent, err := json.Marshal(body)
	if err != nil {
		return "", 0, errors.New("cannot build the token request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.URL, bytes.NewReader(sent))
	if err != nil {
		return "", 0, errors.New("cannot build the token request")
	}
	req.Header.Set("Content-Type", "application/json")
	for name, value := range f.Header {
		req.Header.Set(name, value)
	}
	resp, err := f.Client.Do(req) //nolint:gosec // the address is fixed by the caller
	if err != nil {
		var address *url.Error
		if errors.As(err, &address) {
			err = address.Err
		}
		return "", 0, fmt.Errorf("the token exchange failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	// The body of a refusal is not read: it may repeat the identity token.
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", 0, fmt.Errorf("the token exchange answered %d %s: %s", resp.StatusCode, http.StatusText(resp.StatusCode), f.Hint)
	}
	var reply struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenReply))
	if err != nil || json.Unmarshal(raw, &reply) != nil || !usableToken(reply.AccessToken) || reply.ExpiresIn <= 0 {
		return "", 0, errors.New("the token exchange gave no usable access token")
	}
	f.lock.Lock()
	f.used = jwt
	f.lock.Unlock()
	return reply.AccessToken, time.Duration(reply.ExpiresIn) * time.Second, nil
}

// singleUse tells whether an identity token may be taken only once: it has a
// jti claim, or its claims cannot be read to see that it has none. Nothing is
// verified here, which is the token endpoint's to do.
func singleUse(jwt string) bool {
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		return true
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	var claims map[string]json.RawMessage
	if err != nil || json.Unmarshal(raw, &claims) != nil || claims == nil {
		return true
	}
	_, once := claims["jti"]
	return once
}

// usableToken tells whether token can be a header's value.
func usableToken(token string) bool {
	return token != "" && !strings.ContainsFunc(token, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}
