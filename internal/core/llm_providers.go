package core

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
)

// llmProvider is how one service differs from the OpenAI API.
type llmProvider struct {
	// Used when URL is unset. A service with an address for each account has
	// none.
	url string
	// Works out the address when URL is unset, in place of url.
	deriveURL func(e LLMEndpoint) string
	// Makes the address from the settings, in place of URL and url.
	base func(e LLMEndpoint) string
	// Says why a request was refused, from the reply's body, none of which it
	// repeats. nil if it cannot tell.
	failure func(status int, body []byte) error
	// The API spoken when API is unset, chat completions when unset.
	api string
	// The header an API key is sent in, a bearer token when unset.
	keyHeader llmauth.Header
	headers   map[string]string
	// What is sent when ReasoningEffort or Temperature is unset: nothing,
	// rather than none and 0.
	noEffort, noTemperature bool
	// The service has no reasoning_effort none, so it is left out even when set.
	refusesNone bool
	// Builds the address of a service that has one for each account.
	derive func(e LLMEndpoint, send bool) string
	// Reports settings of the provider's that cannot be right.
	check func(e LLMEndpoint) error
	// Reads how long to wait from the body of a 429.
	retryDelay func(body []byte) time.Duration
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
	"azure":  {keyHeader: llmauth.APIKey, base: azureBaseURL, failure: azureFailure, hints: azureHints},
	"vertex": {derive: vertexURL, check: checkGoogle, adjust: vertexAdjust, retryDelay: googleRetryDelay, hints: vertexHints},
	"gemini": {
		url:   "https://generativelanguage.googleapis.com/v1beta/openai",
		check: checkGoogle, adjust: geminiAdjust, retryDelay: googleRetryDelay, hints: geminiHints,
	},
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
		url: "https://api.anthropic.com/v1", api: "messages", noEffort: true, noTemperature: true,
		hints: map[int]string{http.StatusBadRequest: "check that the model takes structured replies and the ReasoningEffort set"},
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
	// The port is the gateway's default.
	"openclaw": {
		url:    "http://127.0.0.1:18789/v1",
		adjust: openclaw,
		hints: map[int]string{
			http.StatusBadRequest:          "Model is openclaw/ and the agent's name",
			http.StatusUnauthorized:        "APIKey is not the gateway's token or password",
			http.StatusNotFound:            "turn on gateway.http.endpoints.chatCompletions.enabled in OpenClaw",
			http.StatusInternalServerError: "the agent's run failed: see OpenClaw's log",
		},
	},
}

// openClawDanger is what is wrong with asking OpenClaw.
const openClawDanger = "radio messages are untrusted and anyone can transmit one, so a message can be written to trick an agent " +
	"that has tools, and OpenClaw's endpoint gives its caller operator-level control of the gateway. " +
	"If the agent's model is hosted elsewhere, message text leaves this machine, and the program cannot see that. "

// OpenClawWarning is what to show where OpenClaw is chosen. The Provider
// field's description says it word for word.
const OpenClawWarning = "openclaw is not recommended: " + openClawDanger +
	"Point URL at the model server itself instead, with Provider unset: see docs/ai-openclaw.md."

const openClawRisk = openClawDanger +
	"Safer: point this program at the model server itself: leave Provider unset and set URL to its address " +
	"(for Ollama, http://127.0.0.1:11434/v1) and Model to its own name for the model. " +
	"See https://github.com/WPTK-org/better-acars-processor/blob/main/docs/ai-openclaw.md"

// EndpointWarning is what to tell whoever loads a config that asks OpenClaw, or
// "". Only OpenClaw takes a Model such as openclaw/main or agent:main, so one
// without the Provider is taken to be it too.
func (e LLMEndpoint) EndpointWarning() string {
	// The gateway ignores case and surrounding space.
	model := strings.ToLower(strings.TrimSpace(e.Model))
	switch {
	case e.Provider == "openclaw":
		return "LLM Provider openclaw: " + openClawRisk
	case e.Provider == "" && (model == "openclaw" || strings.HasPrefix(model, "openclaw/") ||
		strings.HasPrefix(model, "openclaw:") || strings.HasPrefix(model, "agent:")):
		return "this LLM Model names an OpenClaw agent: " + openClawRisk
	}
	return ""
}

// schemaInPrompt puts the reply's schema in the system message, for a service
// that does not hold the model to it. The reply is checked as every reply is.
func schemaInPrompt(q LLMRequest, body map[string]any) error {
	schema, err := json.Marshal(q.Schema.json())
	if err != nil {
		return err
	}
	body["messages"].([]any)[0] = map[string]string{
		"role": "system", "content": q.System + "\n\nReply with a JSON object of this JSON Schema:\n" + string(schema),
	}
	return nil
}

// openclaw is an agent, not a model. It passes response_format on where the
// model's server takes it, so the schema is in the instructions too, and it has
// no reasoning_effort.
func openclaw(q LLMRequest, body map[string]any) error {
	delete(body, "reasoning_effort")
	return schemaInPrompt(q, body)
}

// deepseek takes no schema.
func deepseek(q LLMRequest, body map[string]any) error {
	if err := schemaInPrompt(q, body); err != nil {
		return err
	}
	body["response_format"] = map[string]any{"type": "json_object"}
	body["max_tokens"] = body["max_completion_tokens"]
	delete(body, "max_completion_tokens")
	return nil
}
