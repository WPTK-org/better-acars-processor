package signin

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
)

// A token is renewed when it has less than this left.
const renewBefore = 5 * time.Minute

// The longest a renewal's request may take, from when the lock is held.
const refreshTimeout = 15 * time.Second

// RenewalTime is the longest a renewal under way takes to reach the file: the
// save made before the refresh token is spent, the request, and the save after.
const RenewalTime = saveFor + refreshTimeout + saveFor

// How often a token that could not be written is tried again when it is asked
// for.
const resaveEvery = 30 * time.Second

var errNoPlan = errors.New("the use of your ChatGPT plan is no longer granted")

func notSignedIn(provider string) error {
	return fmt.Errorf("%w: run better-acars-processor -llm-signin %s", llmauth.ErrNotSignedIn, provider)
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

func (keySource) Invalidate(string) {}

type source struct {
	m                      *Manager
	provider               string
	clientID, clientSecret string
	cached                 *llmauth.Cached

	lock sync.Mutex
	// A token the service refused.
	refused string
	// The account as the file had it when last looked at.
	seen string
	// When a token that could not be written was last tried again.
	resaved time.Time
}

// Token looks at the file first, so that a sign-out or a new sign-in by another
// program counts at once.
func (s *source) Token(ctx context.Context) (string, error) {
	s.resave(ctx, cmp.Or(s.m.ResaveEvery, resaveEvery))
	if now, ok := s.onDisk(); ok {
		s.lock.Lock()
		changed := now != s.seen
		s.seen = now
		s.lock.Unlock()
		if changed {
			s.cached.Reset()
		}
	}
	return s.cached.Token(ctx)
}

// Wait waits for a renewal under way, and writes what could not be written
// before: a stop loses what is only in memory.
func (s *source) Wait(ctx context.Context) {
	s.cached.Wait(ctx)
	s.resave(ctx, 0)
}

// resave writes a renewed token that is only in memory, at most once in every.
func (s *source) resave(ctx context.Context, every time.Duration) {
	if !s.m.isUnsaved(s.provider) {
		return
	}
	s.lock.Lock()
	due := time.Since(s.resaved) >= every
	if due {
		s.resaved = time.Now()
	}
	s.lock.Unlock()
	if due {
		// update writes what is kept. A failure was warned of already.
		_ = s.m.update(ctx, func(*file) (bool, error) { return false, nil })
	}
}

// onDisk is what tells one sign-in and its tokens from another. It is not ok
// when the file cannot be read for now. No lock is needed: the file is replaced
// in one step.
func (s *source) onDisk() (string, bool) {
	data, err := readPrivate(s.m.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", true
	}
	var f file
	if err != nil || json.Unmarshal(data, &f) != nil {
		return "", false
	}
	a := *f.account(s.provider)
	if a == nil {
		return "", true
	}
	return strings.Join([]string{a.ClientID, a.AccessToken, a.RefreshToken, a.Scope}, "\x00"), true
}

// Invalidate makes the next call renew the token the service refused, unless
// another program has already.
func (s *source) Invalidate(refused string) {
	s.lock.Lock()
	s.refused = refused
	s.lock.Unlock()
	s.cached.Invalidate(refused)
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
		defer func() {
			if now, ok := s.onDisk(); ok {
				s.lock.Lock()
				s.seen = now
				s.lock.Unlock()
			}
		}()
		a := *f.account(s.provider)
		if a == nil || a.RefreshToken == "" || s.provider == Gemini && a.ClientID != s.clientID {
			return false, notSignedIn(s.provider)
		}
		if s.provider == ChatGPT && !hasPlanScope(a.Scope) {
			return false, errNoPlan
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
		// Its own time, whatever the wait for the lock left of the caller's: a
		// request given up on may still spend the refresh token.
		post, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshTimeout)
		defer cancel()
		if err := s.m.form(post, endpoint, v, &reply); err != nil {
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
		spent := a.RefreshToken
		a.AccessToken, a.Expiry = reply.AccessToken, reply.expiry()
		if reply.RefreshToken != "" {
			a.RefreshToken = reply.RefreshToken
		}
		if reply.Scope != "" {
			a.Scope = reply.Scope
		}
		// The token works though it cannot be written, so it is used and kept;
		// the next renewal finds the file out before spending anything.
		if err := s.m.save(f); err != nil {
			s.m.keepUnsaved(s.provider, spent, *a)
			if s.m.Warn != nil {
				s.m.Warn(fmt.Sprintf("The renewed %s sign-in is only in memory (%v): make the config's folder writable "+
					"before this program stops, or you will have to sign in again.", s.provider, err))
			}
		}
		if s.provider == ChatGPT && !hasPlanScope(a.Scope) {
			return false, errNoPlan
		}
		token, life = a.AccessToken, time.Until(a.Expiry)
		return false, nil
	})
	if err != nil {
		return "", 0, err
	}
	return token, life, nil
}
