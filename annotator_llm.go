package main

import (
	_ "embed" // the prompts
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

var (
	//go:embed prompts/annotate.md
	llmAnnotatePrompt string
	//go:embed prompts/annotate_reply.md
	llmAnnotateRules string
)

// LLMAnnotator adds what a model says about a message. Its fields are the ones
// below and no others.
type LLMAnnotator struct {
	LLMEndpoint
	// Only provide these fields to future steps.
	SelectedFields []string
}

type llmAnswer struct {
	ModelFeedbackText   string       `json:"model_feedback" ap:"LLMModelFeedbackText"`
	ProcessedNumber     int64        `json:"processed_number" ap:"LLMProcessedNumber"`
	ProcessedText       string       `json:"processed_text" ap:"LLMProcessedText"`
	YesNoQuestionAnswer bool         `json:"question_answer" ap:"LLMYesNoQuestionAnswer"`
	Summary             string       `json:"summary" ap:"LLMSummary"`
	Explanation         string       `json:"explanation" ap:"LLMExplanation"`
	Translation         string       `json:"translation" ap:"LLMTranslation"`
	Extracted           llmExtracted `json:"extracted" ap:"LLMExtracted"`
}

type llmExtracted struct {
	Origin           string `json:"origin"`
	Destination      string `json:"destination"`
	Runway           string `json:"runway"`
	Gate             string `json:"gate"`
	EstimatedArrival string `json:"estimated_arrival"`
}

var llmAnswerSchema = llmSchema{
	"model_feedback": "string", "processed_number": "integer", "processed_text": "string",
	"question_answer": "boolean", "summary": "string", "explanation": "string", "translation": "string",
	"extracted": llmSchema{
		"origin": "string", "destination": "string", "runway": "string",
		"gate": "string", "estimated_arrival": "string",
	},
}

// clean makes every text safe to pass on and keeps the number in range.
func (a *llmAnswer) clean() {
	a.ModelFeedbackText = cleanReply(a.ModelFeedbackText, 500, true)
	a.ProcessedText = cleanReply(a.ProcessedText, llmMaxInputChars, true)
	a.Summary = cleanReply(a.Summary, 200, false)
	a.Explanation = cleanReply(a.Explanation, 1000, true)
	a.Translation = cleanReply(a.Translation, llmMaxInputChars, true)
	e := &a.Extracted
	for _, text := range []*string{&e.Origin, &e.Destination, &e.Runway, &e.Gate, &e.EstimatedArrival} {
		*text = cleanReply(*text, 40, false)
	}
	// 0 is no number. 1.x kept the others from 1 to 100.
	if a.ProcessedNumber != 0 {
		a.ProcessedNumber = min(100, max(1, a.ProcessedNumber))
	}
}

func (a LLMAnnotator) Name() string { return reflect.TypeOf(a).Name() }

func (a LLMAnnotator) Configured() bool { return a.configured() }

func (a LLMAnnotator) info() moduleInfo {
	info := a.LLMEndpoint.info("LLM")
	info.fields = []fieldSetting{{"SelectedFields", a.SelectedFields}}
	return info
}

func (a *LLMAnnotator) secrets() []secretSetting {
	return []secretSetting{{"URL", &a.URL}, {"APIKey", &a.APIKey}}
}

func (a LLMAnnotator) GetDefaultFields() []string { return fieldNames(a.Name(), a.samples()...) }

func (a LLMAnnotator) samples() []any { return []any{llmAnswer{}} }

// Annotate asks the model about the message's text. Without an answer the
// message goes on as it is.
func (a LLMAnnotator) Annotate(s *store, m APMessage) (APMessage, error) {
	state := llmStateOf(s)
	text := GetAPMessageCommonFieldAsString(m, "MessageText")
	if state.off || strings.TrimSpace(text) == "" {
		return m, nil
	}
	var answer llmAnswer
	err := state.ask(llmRequest{
		endpoint:  a.LLMEndpoint,
		system:    llmSystem(a.LLMEndpoint, llmAnnotatePrompt, llmAnnotateRules),
		label:     GetAPMessageCommonFieldAsString(m, "Label"),
		text:      text,
		name:      "annotation",
		schema:    llmAnswerSchema,
		maxTokens: 1536,
	}, &answer)
	if err != nil {
		state.say(false, text, "LLM annotator: no answer: %v", err)
		if errors.Is(err, errNotAsked) {
			return m, nil
		}
		return m, err
	}
	answer.clean()
	if answer == (llmAnswer{}) {
		return m, nil
	}
	added := FormatAsAPMessage(answer, a.Name())
	// An extracted value the message did not state is left out.
	for key, value := range added {
		if strings.Contains(key, "Extracted.") && value == "" {
			delete(added, key)
		}
	}
	selectFields(added, a.SelectedFields)
	var shown []string
	for _, key := range slices.Sorted(maps.Keys(added)) {
		if name, ok := strings.CutPrefix(key, ACARSProcessorPrefix); ok {
			shown = append(shown, fmt.Sprintf("  %s: %#v", name, added[key]))
		}
	}
	state.say(false, text, "LLM annotator:\n%s", strings.Join(shown, "\n"))
	return MergeAPMessages(m, added), nil
}
