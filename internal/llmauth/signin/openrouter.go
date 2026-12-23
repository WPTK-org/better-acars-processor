package signin

import (
	"context"
	"encoding/json"
	"errors"
)

// finishOpenRouter exchanges the code for a key the person controls:
// https://openrouter.ai/docs/use-cases/oauth-pkce
func (s *Session) finishOpenRouter(ctx context.Context, code string) error {
	body, err := json.Marshal(map[string]string{"code": code, "code_verifier": s.verifier, "code_challenge_method": "S256"})
	if err != nil {
		return err
	}
	var reply struct {
		Key string `json:"key"`
	}
	if err := s.m.post(ctx, s.m.Endpoints.OpenRouterKeys, "application/json", string(body), &reply); err != nil {
		return err
	}
	if reply.Key == "" {
		return errors.New("the reply holds no key")
	}
	return s.m.keep(ctx, OpenRouter, account{Key: reply.Key})
}
