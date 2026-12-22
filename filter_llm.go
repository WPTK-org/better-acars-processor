package main

import (
	_ "embed" // the prompts
	"errors"
	"fmt"
	"reflect"
	"strings"
)

var (
	//go:embed prompts/filter.md
	llmFilterPrompt string
	//go:embed prompts/filter_reply.md
	llmFilterRules string
)

// LLMFilter keeps the messages a model says match the user's criteria.
type LLMFilter struct {
	LLMEndpoint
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

var llmVerdictSchema = llmSchema{"interesting": "boolean", "score": "integer", "category": "string", "reason": "string"}

func (f LLMFilter) Name() string { return reflect.TypeOf(f).Name() }

func (f LLMFilter) Configured() bool { return f.configured() }

func (f LLMFilter) info() moduleInfo { return f.LLMEndpoint.info("LLM") }

func (f *LLMFilter) secrets() []secretSetting {
	return []secretSetting{{"URL", &f.URL}, {"APIKey", &f.APIKey}}
}

// Filter asks the model about the message's text.
func (f LLMFilter) Filter(s *store, m APMessage) (filtered bool, reason string, err error) {
	filtered, _, reason, err = f.evaluate(s, m)
	return filtered, reason, err
}

// evaluate is Filter. unchecked means the message went on without a verdict.
// Shadow mode is no check, so it never says so.
func (f LLMFilter) evaluate(s *store, m APMessage) (filtered, unchecked bool, reason string, err error) {
	state := llmStateOf(s)
	if state.off {
		return false, !f.Shadow, "", nil
	}
	text := GetAPMessageCommonFieldAsString(m, "MessageText")
	if strings.TrimSpace(text) == "" {
		return !f.Shadow, false, "message blank", nil
	}
	var v llmVerdict
	err = state.ask(llmRequest{
		endpoint:  f.LLMEndpoint,
		system:    llmSystem(f.LLMEndpoint, llmFilterPrompt, llmFilterRules),
		label:     GetAPMessageCommonFieldAsString(m, "Label"),
		text:      text,
		name:      "verdict",
		schema:    llmVerdictSchema,
		maxTokens: 512,
	}, &v)
	if err != nil {
		filtered = f.FilterOnFailure && !f.Shadow
		state.say(f.Shadow, text, "LLM filter: no verdict, %s: %v", keptOrDropped(filtered), err)
		reason = "no verdict"
		unchecked = !filtered && !f.Shadow
		if errors.Is(err, errNotAsked) {
			return filtered, unchecked, reason, nil
		}
		return filtered, unchecked, reason, fmt.Errorf("%s: %w", f.Name(), err)
	}
	filtered = v.Interesting == f.Invert
	score, category, why := min(100, max(0, v.Score)), cleanReply(v.Category, 40, false), cleanReply(v.Reason, 200, false)
	verdict := keptOrDropped(filtered)
	if f.Shadow {
		verdict = "would " + verdict + " (shadow)"
		filtered = false
	}
	state.say(f.Shadow, text, "LLM filter: %s (score %d, category %q, reason %q)", verdict, score, category, why)
	reason = fmt.Sprintf("score %d, %s: %s", score, category, why)
	if f.Invert {
		reason += " _INVERTED_"
	}
	return filtered, false, reason, nil
}

func keptOrDropped(filtered bool) string {
	if filtered {
		return "drop"
	}
	return "keep"
}
