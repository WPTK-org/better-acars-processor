package signin

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
)

// A token is renewed when it has less than this left.
const renewBefore = 5 * time.Minute

func notSignedIn(provider string) error {
	return fmt.Errorf("not signed in: run better-acars-processor -llm-signin %s", provider)
}

// Source gives the key or access token of the sign-in to provider, renewing it
// as needed. clientID and clientSecret are for gemini. It calls no service
// until a token is asked for.
func (m *Manager) Source(provider, clientID, clientSecret string) llmauth.TokenSource {
	if provider == OpenRouter {
		return keySource{m}
	}
	s := &source{m: m, provider: provider, clientID: clientID, clientSecret: clientSecret}
	s.cached = llmauth.NewCached(s.fetch)
	return s
}

// keySource reads openrouter's key for every request, so that a new sign-in or a
// sign-out counts at once.
type keySource struct{ m *Manager }

func (k keySource) Token(ctx context.Context) (string, error) {
	var key string
	err := k.m.update(ctx, func(f *file) (bool, error) {
		if f.OpenRouter == nil || f.OpenRouter.Key == "" {
			return false, notSignedIn(OpenRouter)
		}
		key = f.OpenRouter.Key
		return false, nil
	})
	return key, err
}

func (keySource) Invalidate() {}

type source struct {
	m                      *Manager
	provider               string
	clientID, clientSecret string
	cached                 *llmauth.Cached

	lock sync.Mutex
	// The last token given, and one the service refused.
	given, refused string
}

func (s *source) Token(ctx context.Context) (string, error) {
	token, err := s.cached.Token(ctx)
	if err == nil {
		s.lock.Lock()
		s.given = token
		s.lock.Unlock()
	}
	return token, err
}

// Invalidate makes the next call renew the token the service refused, unless
// another program has already.
func (s *source) Invalidate() {
	s.lock.Lock()
	s.refused = s.given
	s.lock.Unlock()
	s.cached.Invalidate()
}

// The refresh errors of OpenAI and Google after which only a new sign-in helps.
var spentRefresh = []string{
	"invalid_grant", "invalid_refresh_token", "token_expired", "refresh_token_expired",
	"refresh_token_invalidated", "refresh_token_reused",
}

// fetch takes the token from the file, or renews it there. The file is locked
// throughout, so a refresh token that changes with each use is used once.
func (s *source) fetch(ctx context.Context) (token string, life time.Duration, err error) {
	s.lock.Lock()
	refused := s.refused
	s.lock.Unlock()
	err = s.m.update(ctx, func(f *file) (bool, error) {
		a := *f.account(s.provider)
		if a == nil || a.RefreshToken == "" || s.provider == Gemini && a.ClientID != s.clientID {
			return false, notSignedIn(s.provider)
		}
		if left := time.Until(a.Expiry); left > renewBefore && a.AccessToken != refused {
			token, life = a.AccessToken, left
			return false, nil
		}
		// A token file that cannot be written must be found out before the old
		// refresh token is spent.
		if err := s.m.save(f); err != nil {
			return false, err
		}
		endpoint, v := s.m.Endpoints.GoogleToken, url.Values{
			"grant_type": {"refresh_token"}, "client_id": {a.ClientID}, "refresh_token": {a.RefreshToken},
		}
		if s.provider == ChatGPT {
			endpoint = s.m.Endpoints.ChatGPTToken
			v.Set("resource", chatGPTResource)
		} else {
			v.Set("client_secret", s.clientSecret)
		}
		var reply tokenReply
		if err := s.m.form(ctx, endpoint, v, &reply); err != nil {
			var refusal serviceError
			if errors.As(err, &refusal) && slices.Contains(spentRefresh, refusal.code) {
				a.AccessToken, a.RefreshToken, a.Expiry = "", "", time.Time{}
				return true, fmt.Errorf("the sign-in has ended (%s): %w", refusal.code, notSignedIn(s.provider))
			}
			return false, fmt.Errorf("unable to renew the sign-in: %w", err)
		}
		if reply.AccessToken == "" {
			return false, errors.New("unable to renew the sign-in: the reply holds no token")
		}
		a.AccessToken, a.Expiry = reply.AccessToken, reply.expiry()
		if reply.RefreshToken != "" {
			a.RefreshToken = reply.RefreshToken
		}
		if reply.Scope != "" {
			a.Scope = reply.Scope
		}
		if s.provider == ChatGPT && !hasPlanScope(a.Scope) {
			return true, errors.New("the use of your ChatGPT plan is no longer granted")
		}
		token, life = a.AccessToken, time.Until(a.Expiry)
		return true, nil
	})
	if err != nil {
		return "", 0, err
	}
	return token, life, nil
}
