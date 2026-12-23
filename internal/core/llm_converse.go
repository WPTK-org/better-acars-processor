package core

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/aws/smithy-go/encoding/httpbinding"
)

// converse is Amazon Bedrock's Converse API.
type converse struct{}

func (converse) url(e LLMEndpoint) string {
	base := strings.TrimSuffix(strings.TrimRight(e.baseURL(), "/"), "/openai/v1")
	// Escaped as the AWS SDK does it, the colons and slashes of ARNs included.
	return base + "/model/" + httpbinding.EscapePath(e.Model, true) + "/converse"
}

func (converse) headers(LLMEndpoint, http.Header) {}

func (converse) body(q LLMRequest) ([]byte, error) {
	user, err := q.userMessage()
	if err != nil {
		return nil, err
	}
	schema, err := json.Marshal(q.Schema.json())
	if err != nil {
		return nil, err
	}
	base := bedrockModel(q.Endpoint.Model)
	family, version := claudeVersion(base)
	claude := strings.HasPrefix(base, "anthropic.")

	inference := map[string]any{"maxTokens": cmp.Or(q.Endpoint.MaxOutputTokens, q.MaxTokens)}
	temperature := q.Endpoint.Temperature
	// Newer Claude models take only their own.
	if temperature == nil && !claude && !noSampling(base) {
		temperature = new(float64)
	}
	if temperature != nil && *temperature >= 0 {
		inference["temperature"] = *temperature
	}

	system := q.System
	output := map[string]any{}
	// Elsewhere the schema goes in the instructions. The reply is checked either
	// way.
	if claude && version >= 405 || isBedrockChatModel(base) {
		output["textFormat"] = map[string]any{
			"type":      "json_schema",
			"structure": map[string]any{"jsonSchema": map[string]any{"name": q.Name, "schema": string(schema)}},
		}
	} else {
		system += "\n\nReply with a JSON object of this JSON Schema:\n" + string(schema)
	}

	extra := map[string]any{}
	effort := q.Endpoint.ReasoningEffort
	thinking := func(kind string) { extra["thinking"] = map[string]any{"type": kind} }
	switch {
	case effort == "omit":
	case claude && (effort == "" || effort == "none"):
		// As little thinking as the model allows. Models before Claude 5 do not
		// think unless asked.
		switch {
		case version < 500:
		case version == 500 && family != "fable" && family != "mythos", version == 505 && family == "haiku":
			thinking("disabled")
		case version == 505 && family == "sonnet":
			thinking("between_tools")
		default:
			output["effort"] = "low"
		}
	case effort == "" || effort == "none":
	case claude:
		output["effort"] = effort
	case strings.HasPrefix(base, "amazon.nova-2"):
		extra["reasoningConfig"] = map[string]any{"type": "enabled", "maxReasoningEffort": effort}
	}

	body := map[string]any{
		"system":          []any{map[string]string{"text": system}},
		"messages":        []any{map[string]any{"role": "user", "content": []any{map[string]string{"text": user}}}},
		"inferenceConfig": inference,
	}
	if len(output) > 0 {
		body["outputConfig"] = output
	}
	if len(extra) > 0 {
		body["additionalModelRequestFields"] = extra
	}
	return json.Marshal(body)
}

func (converse) parse(raw []byte) (llmReply, error) {
	var reply struct {
		Output struct {
			Message *struct {
				// A reasoning model's thoughts are blocks of their own, with no
				// text.
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		} `json:"output"`
		StopReason string `json:"stopReason"`
		Usage      struct {
			TotalTokens int64 `json:"totalTokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Output.Message == nil || reply.StopReason == "" {
		return llmReply{tokens: reply.Usage.TotalTokens}, errors.New("the reply is not a Converse reply")
	}
	var text strings.Builder
	for _, block := range reply.Output.Message.Content {
		text.WriteString(block.Text)
	}
	return llmReply{
		text:    text.String(),
		tokens:  reply.Usage.TotalTokens,
		cutOff:  reply.StopReason == "max_tokens" || reply.StopReason == "model_context_window_exceeded",
		refused: reply.StopReason == "guardrail_intervened" || reply.StopReason == "content_filtered",
	}, nil
}
