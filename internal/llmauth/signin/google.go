package signin

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
)

// The scopes Google's Gemini API OAuth guide asks for:
// https://ai.google.dev/gemini-api/docs/oauth
var googleScopes = []string{
	"https://www.googleapis.com/auth/cloud-platform",
	"https://www.googleapis.com/auth/generative-language.retriever",
}

func (s *Session) finishGoogle(ctx context.Context, code string) error {
	var reply tokenReply
	err := s.m.form(ctx, s.m.Endpoints.GoogleToken, url.Values{
		"grant_type": {"authorization_code"}, "client_id": {s.request.ClientID}, "client_secret": {s.request.ClientSecret},
		"code": {code}, "code_verifier": {s.verifier}, "redirect_uri": {s.request.RedirectURL},
	}, &reply)
	if err != nil {
		return err
	}
	if err := s.keepGoogle(ctx, reply); err != nil {
		return s.discard(ctx, err, s.request.ClientID, reply)
	}
	return nil
}

func (s *Session) keepGoogle(ctx context.Context, reply tokenReply) error {
	if reply.AccessToken == "" || reply.RefreshToken == "" {
		return errors.New("the reply lacks a token")
	}
	granted := strings.Fields(reply.Scope)
	for _, scope := range googleScopes {
		if !slices.Contains(granted, scope) {
			return errors.New("not every permission asked for was granted, so nothing was saved")
		}
	}
	return s.m.keep(ctx, Gemini, account{
		ClientID: s.request.ClientID, Scope: reply.Scope,
		AccessToken: reply.AccessToken, RefreshToken: reply.RefreshToken, Expiry: reply.expiry(),
	})
}
