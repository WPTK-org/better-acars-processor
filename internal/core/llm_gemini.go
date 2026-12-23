package core

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
)

// geminiNative is the Gemini API's generateContent, the only API of it that
// Google documents OAuth for.
type geminiNative struct{}

func (geminiNative) url(e LLMEndpoint) string {
	// The provider's own URL, and so a copy of it, ends in the compatible API.
	base := strings.TrimSuffix(strings.TrimRight(e.baseURL(), "/"), "/openai")
	model := strings.TrimPrefix(strings.TrimPrefix(e.Model, "models/"), "google/")
	return base + "/models/" + url.PathEscape(model) + ":generateContent"
}

// headers names the project a browser sign-in's use is counted against, as
// Google's OAuth quickstart does: https://ai.google.dev/gemini-api/docs/oauth.
// With Auth: adc the signer sends it.
func (geminiNative) headers(e LLMEndpoint, h http.Header) {
	if e.Auth != "signin" {
		return
	}
	if project := cmp.Or(e.Google.Project, os.Getenv("GOOGLE_CLOUD_QUOTA_PROJECT"), os.Getenv("GOOGLE_CLOUD_PROJECT")); project != "" {
		h.Set("X-Goog-User-Project", project)
	}
}

// Thinking tokens for 2.5 models, which take a number in place of a level.
var geminiBudgets = map[string]int{"none": 0, "minimal": 1024, "low": 1024, "medium": 8192, "high": 24576}

func (geminiNative) body(q LLMRequest) ([]byte, error) {
	user, err := q.userMessage()
	if err != nil {
		return nil, err
	}
	config := map[string]any{
		"maxOutputTokens":    cmp.Or(q.Endpoint.MaxOutputTokens, q.MaxTokens),
		"responseMimeType":   "application/json",
		"responseJsonSchema": q.Schema.json(),
	}
	model, known := geminiModel(q.Endpoint.Model)
	temperature := q.Endpoint.Temperature
	if temperature == nil {
		temperature = new(float64)
	}
	if *temperature >= 0 && (!known || model.takesTemperature()) {
		config["temperature"] = *temperature
	}
	if known {
		effort := model.effort(q.Endpoint.ReasoningEffort)
		budget, ok := geminiBudgets[effort]
		switch {
		case effort == "":
		case model.major != 2:
			config["thinkingConfig"] = map[string]any{"thinkingLevel": strings.ToUpper(effort)}
		case ok:
			config["thinkingConfig"] = map[string]any{"thinkingBudget": budget}
		}
	}
	part := func(text string) []any { return []any{map[string]string{"text": text}} }
	return json.Marshal(map[string]any{
		"systemInstruction": map[string]any{"parts": part(q.System)},
		"contents":          []any{map[string]any{"role": "user", "parts": part(user)}},
		"generationConfig":  config,
	})
}

var geminiRefusals = []string{"SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY"}

func (geminiNative) parse(raw []byte) (llmReply, error) {
	var reply struct {
		Candidates []struct {
			FinishReason string `json:"finishReason"`
			Content      struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
		Usage struct {
			Total int64 `json:"totalTokenCount"`
		} `json:"usageMetadata"`
	}
	err := json.Unmarshal(raw, &reply)
	out := llmReply{tokens: reply.Usage.Total}
	switch {
	case err == nil && reply.PromptFeedback.BlockReason != "":
		out.refused = true
	case err != nil || len(reply.Candidates) == 0:
		return out, errors.New("the reply is not a generateContent response")
	default:
		candidate := reply.Candidates[0]
		var text strings.Builder
		for _, p := range candidate.Content.Parts {
			if !p.Thought {
				text.WriteString(p.Text)
			}
		}
		out.text = text.String()
		out.cutOff = candidate.FinishReason == "MAX_TOKENS"
		out.refused = slices.Contains(geminiRefusals, candidate.FinishReason)
	}
	return out, nil
}
