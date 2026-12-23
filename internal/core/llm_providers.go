package core

import (
	"encoding/json"
	"net/http"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
)

// llmProvider is how one service differs from the OpenAI API.
type llmProvider struct {
	// Used when URL is unset. A service with an address for each account has
	// none.
	url string
	// Works out the address when URL is unset, in place of url.
	deriveURL func(e LLMEndpoint) string
	// The header an API key is sent in, a bearer token when unset.
	keyHeader llmauth.Header
	headers   map[string]string
	// What is sent when ReasoningEffort or Temperature is unset: nothing,
	// rather than none and 0.
	noEffort, noTemperature bool
	// The service has no reasoning_effort none, so it is left out even when set.
	refusesNone bool
	// Changes the body of a chat completion.
	adjust func(q LLMRequest, body map[string]any) error
	// What to check after a status, in place of the usual words.
	hints map[int]string
}

const reasoningHint = "a reasoning model takes no temperature: set Temperature: -1, and ReasoningEffort: low if none is refused"

// The services by the name Provider takes. The empty one is any compatible
// service.
var llmProviders = map[string]llmProvider{
	"":       {},
	"openai": {url: "https://api.openai.com/v1", hints: map[int]string{http.StatusBadRequest: reasoningHint}},
	"azure": {keyHeader: llmauth.APIKey, hints: map[int]string{
		http.StatusBadRequest: reasoningHint,
		http.StatusNotFound:   "Model is the deployment's name, and URL ends in /openai/v1",
	}},
	"vertex": {},
	"gemini": {url: "https://generativelanguage.googleapis.com/v1beta/openai"},
	"bedrock": {
		deriveURL: bedrockURL, noEffort: true, noTemperature: true, adjust: bedrockChat,
		hints: map[int]string{
			http.StatusBadRequest:      "check the Model's id, and that it takes the Temperature and ReasoningEffort set; API: converse or chat picks the other API",
			http.StatusForbidden:       "check the key or AWS identity, its bedrock:InvokeModel permission, access to the model, and this computer's clock",
			http.StatusNotFound:        "check the Model and the Region: many models are asked by an inference profile, such as us.MODEL or global.MODEL",
			http.StatusTooManyRequests: "Bedrock is throttling: lower MaxConcurrentCalls or ask AWS for a larger quota",
		},
	},
	"anthropic": {
		url: "https://api.anthropic.com/v1", noEffort: true, noTemperature: true,
		hints: map[int]string{http.StatusBadRequest: "check that the model takes structured replies; newer models refuse a Temperature, so remove it"},
	},
	"openrouter": {
		url:     "https://openrouter.ai/api/v1",
		headers: map[string]string{"X-OpenRouter-Title": "better-acars-processor"},
		adjust: func(_ LLMRequest, body map[string]any) error {
			// Only to a host that takes all that is sent, the reply's schema
			// included.
			body["provider"] = map[string]any{"require_parameters": true}
			return nil
		},
		hints: map[int]string{
			http.StatusPaymentRequired: "the account is out of credit",
			http.StatusNotFound:        "check the model's name; if no host takes all that is sent, try ReasoningEffort: omit or Temperature: -1",
		},
	},
	// The address of xAI's quickstart, to which docs.x.ai redirects:
	// https://docs.grok.com/developers/quickstart. api.x.ai, the older one, is in
	// cloudHosts too.
	"xai": {url: "https://api.grok.com/v1", noEffort: true},
	// https://dev.meta.ai/docs
	"meta": {url: "https://api.meta.ai/v1", noEffort: true, refusesNone: true},
	"deepseek": {
		url:    "https://api.deepseek.com",
		adjust: deepseek,
		hints:  map[int]string{http.StatusPaymentRequired: "the account is out of credit"},
	},
}

// deepseek takes no schema, so it goes in the system message and the reply is
// checked as every reply is.
func deepseek(q LLMRequest, body map[string]any) error {
	schema, err := json.Marshal(q.Schema.json())
	if err != nil {
		return err
	}
	body["response_format"] = map[string]any{"type": "json_object"}
	body["messages"].([]any)[0] = map[string]string{
		"role": "system", "content": q.System + "\n\nReply with a JSON object of this JSON Schema:\n" + string(schema),
	}
	body["max_tokens"] = body["max_completion_tokens"]
	delete(body, "max_completion_tokens")
	return nil
}
