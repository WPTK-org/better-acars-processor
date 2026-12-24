package core

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Limits on a streamed reply. The text taken from it keeps to LLMReplyLimit.
const (
	llmStreamLimit = 8 << 20
	llmEventLimit  = 1 << 20
)

// How long a model is left alone after ChatGPT says the plan's limit is
// reached, when it names no time.
const chatGPTLimitPause = 15 * time.Minute

// chatGPTResponses is the OpenAI Responses API as a Sign in with ChatGPT may use
// it: not stored, streamed, without a token limit or a temperature, and sent
// once. https://developers.openai.com/siwc/token-sharing-open-source/preview-limitations
type chatGPTResponses struct{}

func (chatGPTResponses) url(e LLMEndpoint) string {
	return strings.TrimRight(e.baseURL(), "/") + "/responses"
}

func (chatGPTResponses) headers(_ LLMEndpoint, h http.Header) { h.Set("Accept", "text/event-stream") }

func (chatGPTResponses) body(q LLMRequest) ([]byte, error) {
	user, err := q.userMessage()
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"model":        q.Endpoint.Model,
		"instructions": q.System,
		"input":        []any{map[string]string{"role": "user", "content": user}},
		"store":        false,
		"stream":       true,
		"text": map[string]any{"format": map[string]any{
			"type": "json_schema", "name": q.Name, "strict": true, "schema": q.Schema.json(),
		}},
	}
	// Unset sends none: these are mostly reasoning models with their own default.
	if effort := q.Endpoint.ReasoningEffort; effort != "" && effort != "omit" {
		body["reasoning"] = map[string]any{"effort": effort}
	}
	return json.Marshal(body)
}

type responsesEvent struct {
	Type  string `json:"type"`
	Delta string `json:"delta"`
	// Of an error event.
	Code     string `json:"code"`
	Response struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Incomplete struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Output []struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Usage struct {
			TotalTokens int64 `json:"total_tokens"`
		} `json:"usage"`
	} `json:"response"`
}

// parse reads the events of a whole stream.
func (w chatGPTResponses) parse(raw []byte) (llmReply, error) { return w.read(bytes.NewReader(raw)) }

// read follows the stream to response.completed, the only sign of success.
func (chatGPTResponses) read(r io.Reader) (llmReply, error) {
	var (
		reply   llmReply
		text    strings.Builder
		data    []byte
		done    bool
		failure error
	)
	limited := &io.LimitedReader{R: r, N: llmStreamLimit + 1}
	lines := bufio.NewScanner(limited)
	lines.Buffer(make([]byte, 0, 64<<10), llmEventLimit)
	dispatch := func() {
		var event responsesEvent
		raw := data
		data = nil
		if len(raw) == 0 || string(raw) == "[DONE]" {
			return
		}
		if json.Unmarshal(raw, &event) != nil {
			failure = errors.New("an event of the reply is not JSON")
			return
		}
		reply.tokens = max(reply.tokens, event.Response.Usage.TotalTokens)
		switch event.Type {
		case "response.output_text.delta":
			text.WriteString(event.Delta)
		case "response.refusal.delta":
			reply.refused = true
		case "response.completed":
			done = true
			var whole strings.Builder
			for _, item := range event.Response.Output {
				for _, part := range item.Content {
					switch part.Type {
					case "output_text":
						whole.WriteString(part.Text)
					case "refusal":
						reply.refused = true
					}
				}
			}
			if text.Len() == 0 {
				text.WriteString(whole.String())
			}
		case "response.incomplete":
			done = true
			reply.refused = event.Response.Incomplete.Reason == "content_filter"
			reply.cutOff = !reply.refused
		case "response.failed":
			failure = chatGPTFailure(event.Response.Error.Code)
		case "error":
			failure = chatGPTFailure(event.Code)
		}
		if text.Len() > LLMReplyLimit {
			failure = fmt.Errorf("the reply is larger than %d bytes", LLMReplyLimit)
		}
	}
	for !done && failure == nil && lines.Scan() {
		line := lines.Bytes()
		if len(line) == 0 {
			dispatch()
			continue
		}
		value, ok := bytes.CutPrefix(line, []byte("data:"))
		if !ok {
			continue
		}
		if len(data) > 0 {
			data = append(data, '\n')
		}
		data = append(data, bytes.TrimPrefix(value, []byte(" "))...)
		if len(data) > llmEventLimit {
			failure = errors.New("an event of the reply is too large")
		}
	}
	// A stream cut at the limit, or by a time-out, ends in part of an event.
	if !done && failure == nil && limited.N > 0 && (lines.Err() == nil || json.Valid(data)) {
		dispatch()
	}
	reply.text = text.String()
	switch {
	case failure != nil:
		return reply, failure
	case done:
		return reply, nil
	case limited.N <= 0:
		return reply, fmt.Errorf("the reply is larger than %d bytes", llmStreamLimit)
	case lines.Err() != nil:
		return reply, fmt.Errorf("the reply's stream broke: %w", RedactError(lines.Err()))
	}
	return reply, errors.New("the reply's stream ended before it was complete")
}

// The codes OpenAI documents, by what the person has to do. No other words of a
// reply are repeated.
var chatGPTFailures = map[string]struct {
	status int
	hint   string
}{
	"subscription_sharing_usage_limit_exceeded": {http.StatusTooManyRequests, "the ChatGPT plan's usage limit is reached: see Settings, Usage in ChatGPT"},
	"subscription_sharing_usage_unavailable":    {http.StatusServiceUnavailable, "ChatGPT could not check the plan's usage"},
	"subscription_sharing_user_unavailable":     {http.StatusServiceUnavailable, "ChatGPT could not read the account for now"},
	"subscription_sharing_user_not_eligible":    {http.StatusForbidden, "this account or workspace may not use its plan here"},
	"subscription_sharing_unsupported_capability": {http.StatusBadRequest,
		"the request has something a ChatGPT sign-in does not take: check Model and ReasoningEffort"},
}

func chatGPTFailure(code string) error {
	known, ok := chatGPTFailures[code]
	if !ok {
		return errors.New("the service reported that the reply failed")
	}
	status := &StatusError{Method: http.MethodPost, Host: "api.openai.com", Code: known.status}
	if known.status == http.StatusTooManyRequests {
		status.RetryAfter = chatGPTLimitPause
	}
	return fmt.Errorf("%w: %s", status, known.hint)
}

// refused says what a status outside 2xx means with a sign-in.
func (chatGPTResponses) refused(status *StatusError) error {
	hint := statusHint(LLMEndpoint{Provider: "openai"}, status.Code)
	switch status.Code {
	case http.StatusBadRequest:
		hint = "check that the account may use Model and that it takes structured replies, and ReasoningEffort"
	case http.StatusUnauthorized:
		hint = "the ChatGPT sign-in was not accepted: run -llm-signin chatgpt again if this goes on"
	case http.StatusForbidden:
		hint = "ChatGPT does not allow this account or region to use its plan here"
	case http.StatusTooManyRequests:
		hint = chatGPTFailures["subscription_sharing_usage_limit_exceeded"].hint
		if status.RetryAfter == 0 {
			status.RetryAfter = chatGPTLimitPause
		}
	}
	if hint == "" {
		return status
	}
	return fmt.Errorf("%w: %s", status, hint)
}
