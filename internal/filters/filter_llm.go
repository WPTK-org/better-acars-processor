package filters

import (
	_ "embed" // the prompts
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/prompts"
)

// LLMFilter keeps the messages a model says match the user's criteria.
type LLMFilter struct {
	core.LLMEndpoint
	// Whether to filter a message the model gave no usable answer for: an error, too slow or over a daily limit. By default the message goes on.
	FilterOnFailure bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Keep the messages that do not match instead. It does not apply without an answer.
	Invert bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Shadow mode: ask and log the verdict, but filter nothing.
	Shadow bool `json:",omitempty" jsonschema:"default=false" default:"false"`
}

type llmVerdict struct {
	Interesting bool   `json:"interesting"`
	Score       int64  `json:"score"`
	Category    string `json:"category"`
	Reason      string `json:"reason"`
}

var llmVerdictSchema = core.LLMSchema{"interesting": "boolean", "score": "integer", "category": "string", "reason": "string"}

func (f LLMFilter) Name() string { return reflect.TypeOf(f).Name() }

func (f LLMFilter) Configured() bool { return f.Set() }

func (f LLMFilter) Info() core.ModuleInfo { return f.EndpointInfo("LLM") }

func (f *LLMFilter) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "URL", Value: &f.URL}, {Name: "APIKey", Value: &f.APIKey}, {Name: "SignIn: ClientSecret", Value: &f.SignIn.ClientSecret}}
}

// Filter asks the model about the message's text.
func (f LLMFilter) Filter(s *core.Store, m core.APMessage) (filtered bool, reason string, err error) {
	filtered, _, _, reason, err = f.evaluate(s, m)
	return filtered, reason, err
}

// evaluate is Filter. unchecked means the message went on without a verdict,
// and inverted that a verdict was turned around by Invert.
// Shadow mode is no check, so it never says so.
func (f LLMFilter) evaluate(s *core.Store, m core.APMessage) (filtered, unchecked, inverted bool, reason string, err error) {
	state := core.LLMStateOf(s)
	if state.Off {
		return false, !f.Shadow, false, "", nil
	}
	text := core.GetAPMessageCommonFieldAsString(m, "MessageText")
	if strings.TrimSpace(text) == "" {
		return !f.Shadow, false, false, "message blank", nil
	}
	var v llmVerdict
	err = state.Ask(core.LLMRequest{
		Endpoint:  f.LLMEndpoint,
		System:    core.LLMSystem(f.LLMEndpoint, prompts.Filter, prompts.FilterReply),
		Label:     core.GetAPMessageCommonFieldAsString(m, "Label"),
		Text:      text,
		Name:      "verdict",
		Schema:    llmVerdictSchema,
		MaxTokens: 512,
	}, &v)
	if err != nil {
		filtered = f.FilterOnFailure && !f.Shadow
		state.Say(f.Shadow, text, "LLM filter: no verdict, %s: %v", keptOrDropped(filtered), err)
		reason = "no verdict"
		unchecked = !filtered && !f.Shadow
		if errors.Is(err, core.ErrNotAsked) {
			return filtered, unchecked, false, reason, nil
		}
		return filtered, unchecked, false, reason, fmt.Errorf("%s: %w", f.Name(), err)
	}
	filtered = v.Interesting == f.Invert
	score, category, why := min(100, max(0, v.Score)), core.CleanReply(v.Category, 40, false), core.CleanReply(v.Reason, 200, false)
	verdict := keptOrDropped(filtered)
	if f.Shadow {
		verdict = "would " + verdict + " (shadow)"
		filtered = false
	}
	state.Say(f.Shadow, text, "LLM filter: %s (score %d, category %q, reason %q)", verdict, score, category, why)
	reason = fmt.Sprintf("score %d, %s: %s", score, category, why)
	return filtered, false, f.Invert, reason, nil
}

func keptOrDropped(filtered bool) string {
	if filtered {
		return "drop"
	}
	return "keep"
}
