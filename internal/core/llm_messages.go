package core

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// The version of the Anthropic API spoken. It takes no temperature.
const anthropicVersion = "2026-10-21"

var errSchema = errors.New("the model's answer never matched the reply's schema")

// messagesWire is Anthropic's Messages API. Its fields are for the clouds that
// serve it with another address or body.
type messagesWire struct {
	// Where the request goes. Unset is URL with /messages.
	address func(e LLMEndpoint) string
	// Sent as anthropic_version in the body, in place of the header, and then
	// no model is sent: Vertex AI takes both this way, the model in the address.
	bodyVersion string
}

func (w messagesWire) url(e LLMEndpoint) string {
	if w.address != nil {
		return w.address(e)
	}
	return strings.TrimRight(e.baseURL(), "/") + "/messages"
}

func (w messagesWire) headers(e LLMEndpoint, h http.Header) {
	if w.bodyVersion == "" {
		h.Set("anthropic-version", anthropicVersion)
	}
	for name, value := range llmProviders[e.Provider].headers {
		h.Set(name, value)
	}
}

func (w messagesWire) body(q LLMRequest) ([]byte, error) {
	user, err := q.userMessage()
	if err != nil {
		return nil, err
	}
	output := map[string]any{"format": map[string]any{"type": "json_schema", "schema": q.Schema.json()}}
	// Unset sends nothing, and there is no none: thinking cannot be switched off
	// on every model.
	if effort := q.Endpoint.ReasoningEffort; effort != "" && effort != "none" && effort != "omit" {
		output["effort"] = effort
	}
	body := map[string]any{
		"max_tokens":    cmp.Or(q.Endpoint.MaxOutputTokens, q.MaxTokens),
		"system":        q.System,
		"messages":      []any{map[string]string{"role": "user", "content": user}},
		"output_config": output,
	}
	if w.bodyVersion == "" {
		body["model"] = q.Endpoint.Model
	} else {
		body["anthropic_version"] = w.bodyVersion
	}
	return json.Marshal(body)
}

func (messagesWire) parse(raw []byte) (llmReply, error) {
	var reply struct {
		Type       string `json:"type"`
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			Input         int64 `json:"input_tokens"`
			Output        int64 `json:"output_tokens"`
			CacheCreation int64 `json:"cache_creation_input_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
		} `json:"usage"`
	}
	err := json.Unmarshal(raw, &reply)
	used := reply.Usage.Input + reply.Usage.Output + reply.Usage.CacheCreation + reply.Usage.CacheRead
	if err != nil || reply.Type != "message" {
		return llmReply{tokens: used}, errors.New("the reply is not a Messages API message")
	}
	// Thinking blocks come before the answer and are not part of it.
	var text strings.Builder
	for _, block := range reply.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	result := llmReply{
		text:    text.String(),
		tokens:  used,
		cutOff:  reply.StopReason == "max_tokens" || reply.StopReason == "model_context_window_exceeded",
		refused: reply.StopReason == "refusal",
	}
	if reply.StopReason == "schema_enforcement_failed" {
		return result, errSchema
	}
	return result, nil
}
