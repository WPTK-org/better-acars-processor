package core

// Claude models on Microsoft Foundry and on Google Vertex AI. Both speak
// Anthropic's Messages API (llm_messages.go) at an address of their own, with
// the sign-in of their cloud.

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// The anthropic_version both Google's and Anthropic's Vertex AI docs give.
const vertexAnthropicVersion = "vertex-2023-10-16"

// cloudClaude tells whether the endpoint asks a Claude model on Azure or Vertex
// AI: API: messages says so, and with API unset the Model's name does. A Foundry
// deployment is named after its model unless you choose another name.
func (e LLMEndpoint) cloudClaude() bool {
	if e.Provider != "azure" && e.Provider != "vertex" {
		return false
	}
	return e.API == "messages" || e.API == "" && e.claudeName()
}

// claudeName tells whether the Model is named as a Claude model is.
func (e LLMEndpoint) claudeName() bool {
	if e.Provider == "vertex" {
		return strings.HasPrefix(e.vertexClaudeModel(), "claude-")
	}
	return strings.HasPrefix(strings.ToLower(e.Model), "claude-")
}

// vertexClaudeModel is the Model as the address names it, which holds the
// publisher already.
func (e LLMEndpoint) vertexClaudeModel() string { return strings.TrimPrefix(e.Model, "anthropic/") }

// The ids of Vertex AI, such as claude-sonnet-5-6 or claude-haiku-4-5@20251001.
var vertexClaudeID = regexp.MustCompile(`^claude-[a-z0-9-]+(@[a-z0-9]+)?$`)

// vertexClaudeURL is where a Claude model on Vertex AI is asked. A URL set
// stands for the part before /publishers.
func vertexClaudeURL(e LLMEndpoint) string {
	base := e.URL
	if base == "" {
		base = vertexRoot(e, true)
	}
	return strings.TrimRight(base, "/") + "/publishers/anthropic/models/" + url.PathEscape(e.vertexClaudeModel()) + ":rawPredict"
}

// checkVertexClaude reports an API or a Model that cannot be right together.
func checkVertexClaude(e LLMEndpoint) error {
	switch {
	case !e.cloudClaude():
		if e.claudeName() {
			return errors.New("on Vertex AI, Claude models speak the Messages API: remove API")
		}
	case !vertexClaudeID.MatchString(e.vertexClaudeModel()):
		return errors.New("with API: messages on Vertex AI, Model is a Claude model's id, such as claude-sonnet-5-6")
	}
	return nil
}

// azureClaudePath is the base of Claude's Messages API, from the path of an
// address of Azure's. Another path, such as a gateway's, is kept.
func azureClaudePath(path string) string {
	path = strings.TrimSuffix(path, "/messages")
	// An OpenAI address of the resource or a project, maybe copied whole.
	openai := strings.TrimSuffix(strings.TrimSuffix(path, "/chat/completions"), "/v1")
	switch {
	case path == "" || path == "/openai" || strings.HasPrefix(path, "/openai/") || azureProjectPath.MatchString(openai):
		return "/anthropic/v1"
	case strings.HasSuffix(path, "/anthropic"):
		return path + "/v1"
	}
	return path
}

// What to check after a status, for Claude on each cloud.
var claudeCloudHints = map[string]map[int]string{
	"azure": {
		http.StatusBadRequest:   "check that the model takes structured replies and the ReasoningEffort set",
		http.StatusUnauthorized: "the service does not accept the key or token: check APIKey, or the identity's tenant and Azure.Scope",
		http.StatusForbidden: "give the identity the role Foundry User or Cognitive Services User on the Foundry resource, " +
			"and wait some minutes; or the resource's network rules refuse this machine",
		http.StatusNotFound: "Model is the deployment's name, and Claude is served at " +
			"https://RESOURCE.services.ai.azure.com/anthropic",
		http.StatusTooManyRequests: "the deployment's requests or tokens per minute are used up",
	},
	"vertex": {
		http.StatusBadRequest: "check the Model's id and ReasoningEffort, and that the organization policy " +
			"vertexai.allowedPartnerModelFeatures allows structured_outputs; " + googleDocs,
		http.StatusForbidden: "grant the identity roles/aiplatform.user (Vertex AI User), enable the model in Model Garden, " +
			"and check that the organization policy allows the model and structured_outputs; " + googleDocs,
		http.StatusNotFound: "check Google.Project, Model and Google.Location: newer Claude models are only at global, us and eu",
	},
}
