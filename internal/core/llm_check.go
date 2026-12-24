package core

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// TestLLMEndpoint asks the model one small made-up question, to show whether
// the settings work: nil if it answers as asked. It keeps to
// MessageTextLeavesThisMachine, and counts against neither the daily limits nor
// the service's record of failures. UserPrompt need not be set. A relative
// APIKeyFile is taken from the working folder, so pass settings that
// ResolvePaths has seen, as a loaded config's have.
func TestLLMEndpoint(ctx context.Context, e LLMEndpoint) error {
	switch {
	case e.baseURL() == "" && e.Provider == "bedrock":
		_, err := e.region()
		return fmt.Errorf("LLM: %w", err)
	case e.baseURL() == "":
		return errors.New("LLM: URL is not set")
	case !IsWebAddress(e.baseURL()):
		return errors.New("LLM: URL is not an http:// or https:// address")
	case e.Model == "":
		return errors.New("LLM: Model is not set")
	}
	e.UserPrompt = "Reply with ok set to true."
	if problems := errors.Join(e.EndpointInfo("LLM").Problems...); problems != nil {
		return problems
	}
	timeout := llmTimeout
	if e.Timeout > 0 {
		timeout = time.Duration(e.Timeout) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := newLLMClient(e.MessageTextLeavesThisMachine)
	defer client.CloseIdleConnections()
	auth, err := newAuthorizer(e, client)
	if err != nil {
		return err
	}
	defer waitForSignIns(auth)
	schema := LLMSchema{"ok": "boolean"}
	body, err := e.wire().body(LLMRequest{
		Endpoint:  e,
		System:    "This is a connection test. " + e.UserPrompt + " The reply is one JSON object.",
		Text:      "CONNECTION TEST",
		Name:      "test",
		Schema:    schema,
		MaxTokens: 512,
	})
	if err != nil {
		return err
	}
	// Not logged: the settings that say to may be on their way out, as this can be
	// asked for while a config is applied.
	reply, err := exchange(ctx, client, auth, e, body, false, func() (func(int64, error), error) {
		return func(int64, error) {}, nil
	}, func() bool { return true })
	if err != nil {
		return err
	}
	var answer struct {
		OK bool `json:"ok"`
	}
	return decodeReply(reply, schema, &answer)
}
