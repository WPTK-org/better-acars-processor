package signin

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"
)

// How often a revocation is tried, and the wait before the second try.
const revokeTries = 3

var revokeWait = time.Second

// SignOut ends the sign-in to provider and says what the person has to know.
// What is kept is cleared even when the service cannot be told.
func (m *Manager) SignOut(ctx context.Context, provider string) (note string, err error) {
	var old account
	err = m.update(ctx, func(f *file) (bool, error) {
		slot := f.account(provider)
		a := *slot
		if a == nil {
			note = "There was no sign-in to end."
			return false, nil
		}
		old = *a
		switch {
		case provider != ChatGPT:
			*slot = nil
		case a.RefreshToken == "" && a.AccessToken == "":
			*slot = nil
			note = "The registration with ChatGPT is forgotten."
		default:
			// The registration stays, for the next sign-in.
			*slot = &account{ClientID: a.ClientID, Subject: a.Subject, Email: a.Email}
		}
		return true, nil
	})
	if err != nil || note != "" {
		return note, err
	}
	switch provider {
	case OpenRouter:
		return "The key is deleted here. It still works until you delete it at https://openrouter.ai/settings/keys.", nil
	default:
		if old.RefreshToken != "" {
			err = m.end(ctx, provider, old.ClientID, old.RefreshToken, "refresh_token")
		}
	}
	if err != nil {
		return "Signed out here, but the service did not confirm it (" + err.Error() + "). Disconnect the app in " + connections(provider) + ".", nil
	}
	return "Signed out.", nil
}

// connections is where the person disconnects the program.
func connections(provider string) string {
	if provider == ChatGPT {
		return "ChatGPT's settings"
	}
	return "https://myaccount.google.com/connections"
}

// end revokes a token of ChatGPT or Google.
func (m *Manager) end(ctx context.Context, provider, clientID, token, kind string) error {
	if provider != ChatGPT {
		return m.revoke(ctx, m.Endpoints.GoogleRevoke, url.Values{"token": {token}})
	}
	d, err := m.discover(ctx)
	if err != nil {
		return err
	}
	return m.revoke(ctx, d.Revocation, url.Values{"token": {token}, "token_type_hint": {kind}, "client_id": {clientID}})
}

// discard ends the tokens of a sign-in that failed with why and was not kept,
// or else says where the person can.
func (s *Session) discard(ctx context.Context, why error, clientID string, reply tokenReply) error {
	token, kind := reply.RefreshToken, "refresh_token"
	if token == "" {
		token, kind = reply.AccessToken, "access_token"
	}
	if token == "" {
		return why
	}
	provider := s.request.Provider
	// The caller's time may be what ran out.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	// Google's revocation ends every token of the project, a kept one too.
	if provider == Gemini {
		keeps := false
		err := s.m.update(ctx, func(f *file) (bool, error) {
			keeps = f.Gemini != nil && f.Gemini.RefreshToken != ""
			return false, nil
		})
		if err != nil || keeps {
			return fmt.Errorf("%w. The tokens just given were not revoked, as that could end the sign-in already kept: "+
				"to end both, disconnect the app at %s", why, connections(provider))
		}
	}
	if err := s.m.end(ctx, provider, clientID, token, kind); err != nil {
		return fmt.Errorf("%w. The tokens given could not be revoked: disconnect the app in %s", why, connections(provider))
	}
	return fmt.Errorf("%w. The tokens given were revoked", why)
}

func (m *Manager) revoke(ctx context.Context, endpoint string, v url.Values) (err error) {
	for try := range revokeTries {
		if try > 0 {
			select {
			case <-ctx.Done():
				return err
			case <-time.After(revokeWait << (try - 1)):
			}
		}
		if err = m.form(ctx, endpoint, v, nil); err == nil {
			return nil
		}
		var refusal serviceError
		if errors.As(err, &refusal) && refusal.status < 500 {
			return err
		}
	}
	return err
}
