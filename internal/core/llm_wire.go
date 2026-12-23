package core

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

// wireFormat is one API's shape: where a question goes, what is sent and how the
// answer is read.
type wireFormat interface {
	url(e LLMEndpoint) string
	// headers adds what the API or the provider wants besides the key.
	headers(e LLMEndpoint, h http.Header)
	body(q LLMRequest) ([]byte, error)
	// parse reads a 2xx reply. Its errors do not repeat it.
	parse(raw []byte) (llmReply, error)
}

// llmReply is what a reply says, whatever its shape.
type llmReply struct {
	text string
	// The tokens the service says it used, 0 if it does not say.
	tokens int64
	// The reply reached its token limit.
	cutOff bool
	// The model or a content filter would not answer.
	refused bool
}

// The APIs by the name API takes.
var llmAPIs = map[string]wireFormat{"chat": chatCompletions{}, "messages": messagesWire{}, apiConverse: converse{}}

// wire is the API the endpoint speaks.
func (e LLMEndpoint) wire() wireFormat {
	if e.Auth == "signin" {
		if wire := signInWire(e); wire != nil {
			return wire
		}
	}
	// With an OAuth token the Gemini API is asked in its own format, unless API
	// says otherwise.
	if e.API == "" && e.Provider == "gemini" && e.Auth == "adc" {
		return geminiNative{}
	}
	if e.Provider == "bedrock" && e.API == "" && e.bedrockAPI() == apiConverse {
		return converse{}
	}
	if e.cloudClaude() {
		if e.Provider == "vertex" {
			return messagesWire{address: vertexClaudeURL, bodyVersion: vertexAnthropicVersion}
		}
		return messagesWire{}
	}
	if wire, ok := llmAPIs[cmp.Or(e.API, llmProviders[e.Provider].api)]; ok {
		return wire
	}
	return chatCompletions{}
}

// streamingWire reads its reply as it arrives, and its requests are sent once.
type streamingWire interface {
	wireFormat
	read(r io.Reader) (llmReply, error)
	// refused is the error for a status outside 2xx.
	refused(status *StatusError) error
}

// userMessage is the radio message as the model gets it: data, in one JSON
// object that its text cannot end.
func (q LLMRequest) userMessage() (string, error) {
	limit := cmp.Or(q.Endpoint.MaxInputChars, LLMMaxInputChars)
	text := clipText(q.Text, limit)
	message := map[string]string{
		"label":        clipText(q.Label, 8),
		"message_text": text,
	}
	if meaning := LabelDescription(q.Label); meaning != "" {
		message["label_meaning"] = meaning
	}
	// The limit is for both, as the decoded text repeats the message's.
	if decoded := clipText(q.Decoded, limit-utf8.RuneCountInString(text)); decoded != "" {
		message["decoded"] = decoded
	}
	data, err := json.Marshal(message)
	return "The radio message, as data:\n" + string(data), err
}

// chatCompletions is the OpenAI /chat/completions API, which Ollama and most
// services serve.
type chatCompletions struct{}

func (chatCompletions) url(e LLMEndpoint) string {
	base := e.baseURL()
	// A part of the address may have to be asked for over the network.
	if p := llmProviders[e.Provider]; e.URL == "" && p.derive != nil {
		base = p.derive(e, true)
	}
	return strings.TrimRight(base, "/") + "/chat/completions"
}

func (chatCompletions) headers(e LLMEndpoint, h http.Header) {
	for name, value := range llmProviders[e.Provider].headers {
		h.Set(name, value)
	}
}

func (chatCompletions) body(q LLMRequest) ([]byte, error) {
	user, err := q.userMessage()
	if err != nil {
		return nil, err
	}
	provider := llmProviders[q.Endpoint.Provider]
	body := map[string]any{
		"model": q.Endpoint.Model,
		"messages": []any{
			map[string]string{"role": "system", "content": q.System},
			map[string]string{"role": "user", "content": user},
		},
		"max_completion_tokens": cmp.Or(q.Endpoint.MaxOutputTokens, q.MaxTokens),
		"response_format": map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": q.Name, "strict": true, "schema": q.Schema.json()},
		},
	}
	effort := q.Endpoint.ReasoningEffort
	if effort == "" && !provider.noEffort {
		effort = "none"
	}
	if effort != "" && effort != "omit" && (effort != "none" || !provider.refusesNone) {
		body["reasoning_effort"] = effort
	}
	temperature := q.Endpoint.Temperature
	if temperature == nil && !provider.noTemperature {
		temperature = new(float64)
	}
	if temperature != nil && *temperature >= 0 {
		body["temperature"] = *temperature
	}
	if provider.adjust != nil {
		if err := provider.adjust(q, body); err != nil {
			return nil, err
		}
	}
	return json.Marshal(body)
}

func (chatCompletions) parse(raw []byte) (llmReply, error) {
	var reply struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content string `json:"content"`
				Refusal string `json:"refusal"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int64 `json:"total_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &reply) != nil || len(reply.Choices) == 0 {
		return llmReply{tokens: reply.Usage.TotalTokens}, errors.New("the reply is not a chat completion")
	}
	choice := reply.Choices[0]
	return llmReply{
		text:    choice.Message.Content,
		tokens:  reply.Usage.TotalTokens,
		cutOff:  choice.FinishReason == "length",
		refused: choice.FinishReason == "content_filter" || choice.Message.Refusal != "",
	}, nil
}
