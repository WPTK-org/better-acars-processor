package signin

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
)

// Sign in with ChatGPT for open-source apps that run locally:
// https://developers.openai.com/siwc/token-sharing-open-source
const (
	chatGPTScopes   = "openid profile email offline_access resource.invoke " + chatGPTPlanScope
	chatGPTResource = "https://api.openai.com/v1"
	// What lets a request use the person's plan.
	chatGPTPlanScope = "chatgpt.tokens.use.direct"
	// The client ID that registers this installation and gets it its own.
	chatGPTRegister = "dynamic_agent_client"
)

var clientIDForm = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}$`)

// newHostID is a random UUID in the form OpenAI takes.
func newHostID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("urn:uuid:%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func hasPlanScope(scope string) bool { return slices.Contains(strings.Fields(scope), chatGPTPlanScope) }

func (s *Session) finishChatGPT(ctx context.Context, code, issued string) error {
	clientID := s.clientID
	switch {
	case clientID == "":
		if !clientIDForm.MatchString(issued) || issued == chatGPTRegister {
			return errors.New("the reply holds no client ID, so the registration did not finish: start again")
		}
		clientID = issued
	case issued != "" && issued != clientID:
		return errors.New("the reply is for another client ID: start again")
	}
	var reply tokenReply
	err := s.m.form(ctx, s.m.Endpoints.ChatGPTToken, url.Values{
		"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {code},
		"code_verifier": {s.verifier}, "redirect_uri": {s.request.RedirectURL}, "resource": {chatGPTResource},
	}, &reply)
	if err != nil {
		return err
	}
	if err := s.keepChatGPT(ctx, clientID, reply); err != nil {
		return s.discard(ctx, err, clientID, reply)
	}
	return nil
}

func (s *Session) keepChatGPT(ctx context.Context, clientID string, reply tokenReply) error {
	switch {
	case reply.AccessToken == "" || reply.RefreshToken == "":
		return errors.New("the reply lacks a token")
	case !hasPlanScope(reply.Scope):
		return errors.New("signed in, but the use of your ChatGPT plan was not granted, so nothing was saved")
	}
	who, err := s.m.identity(ctx, reply.IDToken, clientID, s.nonce)
	if err != nil {
		return err
	}
	return s.m.update(ctx, func(f *file) (bool, error) {
		if old := f.ChatGPT; old != nil && old.ClientID == clientID && old.Subject != "" && old.Subject != who.Subject {
			return false, errors.New("that is another account than the one kept: run -llm-signout chatgpt twice to forget it, then sign in")
		}
		f.ChatGPT = &account{
			ClientID: clientID, Subject: who.Subject, Email: who.Email, Scope: reply.Scope,
			AccessToken: reply.AccessToken, RefreshToken: reply.RefreshToken, Expiry: reply.expiry(),
		}
		return true, nil
	})
}

// Model is one the signed-in account may use.
type Model struct {
	Slug string `json:"slug"`
	Name string `json:"display_name"`
}

// Models lists the models the signed-in ChatGPT account may use.
func (m *Manager) Models(ctx context.Context) ([]Model, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	source := m.Source(ChatGPT, "", "")
	// A renewal goes on when the caller gives up: it has to reach the file
	// before the caller says it is done.
	defer func() {
		if w, ok := source.(llmauth.Waiter); ok {
			wait, cancel := context.WithTimeout(context.WithoutCancel(ctx), RenewalTime)
			defer cancel()
			w.Wait(wait)
		}
	}()
	token, err := source.Token(ctx)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Models []struct {
			Model
			Visibility string `json:"visibility"`
		} `json:"models"`
	}
	if err := m.get(ctx, m.Endpoints.ChatGPTModels, token, &reply); err != nil {
		return nil, err
	}
	var models []Model
	for _, model := range reply.Models {
		if model.Visibility == "list" {
			models = append(models, model.Model)
		}
	}
	return models, nil
}
