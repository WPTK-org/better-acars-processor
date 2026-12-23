package signin

import (
	"context"
	"errors"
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
	case ChatGPT:
		if old.RefreshToken != "" {
			var d discovery
			if d, err = m.discover(ctx); err == nil {
				err = m.revoke(ctx, d.Revocation, url.Values{
					"token": {old.RefreshToken}, "token_type_hint": {"refresh_token"}, "client_id": {old.ClientID},
				})
			}
		}
	default:
		if old.RefreshToken != "" {
			err = m.revoke(ctx, m.Endpoints.GoogleRevoke, url.Values{"token": {old.RefreshToken}})
		}
	}
	if err != nil {
		where := "https://myaccount.google.com/connections"
		if provider == ChatGPT {
			where = "ChatGPT's settings"
		}
		return "Signed out here, but the service did not confirm it (" + err.Error() + "). Disconnect the app in " + where + ".", nil
	}
	return "Signed out.", nil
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
