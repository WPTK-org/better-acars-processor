package annotators

import (
	_ "embed" // the prompts
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/prompts"
)

// LLMAnnotator adds what a model says about a message. Its fields are the ones
// below and no others.
type LLMAnnotator struct {
	core.LLMEndpoint
	// Only provide these fields to future steps.
	SelectedFields []string
}

type LLMAnswer struct {
	ModelFeedbackText   string       `json:"model_feedback" ap:"LLMModelFeedbackText"`
	ProcessedNumber     int64        `json:"processed_number" ap:"LLMProcessedNumber"`
	ProcessedText       string       `json:"processed_text" ap:"LLMProcessedText"`
	YesNoQuestionAnswer bool         `json:"question_answer" ap:"LLMYesNoQuestionAnswer"`
	Summary             string       `json:"summary" ap:"LLMSummary"`
	Explanation         string       `json:"explanation" ap:"LLMExplanation"`
	Translation         string       `json:"translation" ap:"LLMTranslation"`
	Extracted           LLMExtracted `json:"extracted" ap:"LLMExtracted"`
}

type LLMExtracted struct {
	Origin           string `json:"origin"`
	Destination      string `json:"destination"`
	Runway           string `json:"runway"`
	Gate             string `json:"gate"`
	EstimatedArrival string `json:"estimated_arrival"`
}

var llmAnswerSchema = core.LLMSchema{
	"model_feedback": "string", "processed_number": "integer", "processed_text": "string",
	"question_answer": "boolean", "summary": "string", "explanation": "string", "translation": "string",
	"extracted": core.LLMSchema{
		"origin": "string", "destination": "string", "runway": "string",
		"gate": "string", "estimated_arrival": "string",
	},
}

// The shapes of the extracted values. A small model fills them with whatever
// machine data the message holds.
var (
	llmAirport = regexp.MustCompile(`^[A-Z]{3,4}$`)
	llmRunway  = regexp.MustCompile(`^(0?[1-9]|[12][0-9]|3[0-6])[LRC]?$`)
	llmGate    = regexp.MustCompile(`^[A-Z]{0,2}[0-9]{1,3}[A-Z]?$`)
	llmTime    = regexp.MustCompile(`^([01][0-9]|2[0-3]):?[0-5][0-9]$`)
)

var (
	// The words of a message.
	llmWord = regexp.MustCompile(`[A-Z0-9]+`)
	// The colon in a time or after a prefix, which would split a word.
	llmColon = regexp.MustCompile(`([0-9]):([0-9])|\b(RW|RWY|GATE|GTE?|ETA):`)
)

// wordsOf are the message's words in upper case.
func wordsOf(message string) []string {
	return llmWord.FindAllString(llmColon.ReplaceAllString(strings.ToUpper(message), "$1$2$3"), -1)
}

// stated returns value in upper case if it has the shape and is one of the
// words, after one of the prefixes wordPattern allows, else nothing. A word that
// only contains it does not count: 27 is not in 12750.
func stated(value string, shape *regexp.Regexp, message []string, wordPattern func(string) string) string {
	value = strings.ToUpper(strings.TrimSpace(value))
	if !shape.MatchString(value) || !slices.ContainsFunc(message, regexp.MustCompile("^(?:"+wordPattern(value)+")$").MatchString) {
		return ""
	}
	return value
}

// A four-letter code is often written against digits, as in a leg number.
func runwayWord(runway string) string {
	runway = strings.TrimPrefix(runway, "0")
	// A side the model left off may be in the message.
	if last := runway[len(runway)-1]; last >= '0' && last <= '9' {
		runway += "[LRC]?"
	}
	return "(?:RWY?)?0?" + runway
}

func gateWord(gate string) string { return "(?:GATE|GTE?)?" + gate }

func timeWord(at string) string { return "(?:ETA|EON)?" + strings.ReplaceAll(at, ":", "") + "Z?" }

// An airport is an origin or destination only where the message says which it
// is, or as a report's route pair: a lone code in a header, an address or a ground
// station is neither, as it need not be an end of this flight.
// shortcut: the words that say so are these few; add one when real traffic has it.
var (
	llmOriginMarks      = []string{"DA", "ORG", "ORIG", "ORIGIN", "DEP", "DEPARTED", "DEPARTING", "FROM"}
	llmDestinationMarks = []string{"AA", "DEST", "DESTINATION", "DSTN"}
)

// The two automatic reports whose fields are known. Each holds an arrival time
// as HHMMSS, which elsewhere cannot be told from a day and time.
var (
	// The last two fields: the arrival time and the destination.
	llmPositionReport = regexp.MustCompile(`^\s*POSN [^\n]*,\s*([0-9]{6}),\s*([A-Z]{4})\s*$`)
	// After /DT and the destination: runway, fuel, arrival time.
	llmProgressReport = regexp.MustCompile(`^\s*PRG/.*?DT([A-Z]{3,4}),\s*[0-9]{2}[LRCO]?,\s*[0-9]+,\s*([0-9]{6})\b`)
)

// reportFields are the destination and arrival time, as HHMM, of a known report.
func reportFields(message string) (destination, arrival string) {
	message = strings.ToUpper(message)
	if m := llmPositionReport.FindStringSubmatch(message); m != nil {
		return m[2], m[1][:4]
	}
	if m := llmProgressReport.FindStringSubmatch(message); m != nil {
		return m[1], m[2][:4]
	}
	return "", ""
}

// markedAirport returns value in upper case if a word of marks comes just before
// it.
func markedAirport(value string, message, marks []string) string {
	value = strings.ToUpper(strings.TrimSpace(value))
	if !llmAirport.MatchString(value) {
		return ""
	}
	for i := 1; i < len(message); i++ {
		if message[i] == value && slices.Contains(marks, message[i-1]) {
			return value
		}
	}
	return ""
}

// routePair tells whether the message holds the two codes as a flight's route,
// the way automatic reports head their lines: written together, with any digits
// around them, or as two fields side by side. Headers that only space or slash
// them apart do not count, as either may be a ground station.
func routePair(from, to string, text string, message []string) bool {
	if len(from) != 4 || len(to) != 4 || !llmAirport.MatchString(from) || !llmAirport.MatchString(to) {
		return false
	}
	together := regexp.MustCompile("^[0-9]*" + from + to + "[0-9]*$")
	fields := regexp.MustCompile("(?m)(?:^|,)[ \t]*" + from + "[ \t]*,[ \t]*" + to + "[ \t]*(?:,|\r?$)")
	return slices.ContainsFunc(message, together.MatchString) || fields.MatchString(strings.ToUpper(text))
}

func statedDestination(value string, message []string, report string) string {
	upper := strings.ToUpper(strings.TrimSpace(value))
	if !llmAirport.MatchString(upper) {
		return ""
	}
	// DT written against the code, as progress reports do.
	if upper == report || slices.Contains(message, "DT"+upper) {
		return upper
	}
	for i := 2; i < len(message); i++ {
		if message[i] == upper && message[i-1] == "TO" && (message[i-2] == "DIVERTING" || message[i-2] == "DIVERTED") {
			return upper
		}
	}
	return markedAirport(upper, message, llmDestinationMarks)
}

// Clean makes every text safe to pass on, keeps the number in range and drops
// an extracted value that does not look right or is not in the message.
func (a *LLMAnswer) Clean(message string) {
	a.ModelFeedbackText = core.CleanReply(a.ModelFeedbackText, 500, true)
	a.ProcessedText = core.CleanReply(a.ProcessedText, core.LLMMaxInputChars, true)
	a.Summary = core.CleanReply(a.Summary, 200, false)
	a.Explanation = core.CleanReply(a.Explanation, 1000, true)
	a.Translation = core.CleanReply(a.Translation, core.LLMMaxInputChars, true)
	e := &a.Extracted
	said := wordsOf(message)
	destination, arrival := reportFields(message)
	from, to := strings.ToUpper(strings.TrimSpace(e.Origin)), strings.ToUpper(strings.TrimSpace(e.Destination))
	if routePair(from, to, message, said) {
		e.Origin, e.Destination = from, to
	} else {
		e.Origin = markedAirport(e.Origin, said, llmOriginMarks)
		e.Destination = statedDestination(e.Destination, said, destination)
	}
	e.Runway = stated(e.Runway, llmRunway, said, runwayWord)
	e.Gate = stated(e.Gate, llmGate, said, gateWord)
	at := strings.TrimSpace(e.EstimatedArrival)
	if !llmTime.MatchString(at) || strings.ReplaceAll(at, ":", "") != arrival {
		at = stated(at, llmTime, said, timeWord)
	}
	e.EstimatedArrival = at
	// 0 is no number. 1.x kept the others from 1 to 100.
	if a.ProcessedNumber != 0 {
		a.ProcessedNumber = min(100, max(1, a.ProcessedNumber))
	}
}

func (a LLMAnnotator) Name() string { return reflect.TypeOf(a).Name() }

func (a LLMAnnotator) Configured() bool { return a.Set() }

func (a LLMAnnotator) Info() core.ModuleInfo {
	info := a.EndpointInfo("LLM")
	info.Fields = []core.FieldSetting{{Name: "SelectedFields", Fields: a.SelectedFields}}
	return info
}

func (a *LLMAnnotator) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "URL", Value: &a.URL}, {Name: "APIKey", Value: &a.APIKey}}
}

func (a LLMAnnotator) GetDefaultFields() []string { return core.FieldNames(a.Name(), a.Samples()...) }

func (a LLMAnnotator) Samples() []any { return []any{LLMAnswer{}} }

// Annotate asks the model about the message's text. Without an answer the
// message goes on as it is.
func (a LLMAnnotator) Annotate(s *core.Store, m core.APMessage) (core.APMessage, error) {
	state := core.LLMStateOf(s)
	text := core.GetAPMessageCommonFieldAsString(m, "MessageText")
	if state.Off || strings.TrimSpace(text) == "" {
		return m, nil
	}
	var answer LLMAnswer
	err := state.Ask(core.LLMRequest{
		Endpoint:  a.LLMEndpoint,
		System:    core.LLMSystem(a.LLMEndpoint, prompts.Annotate, prompts.AnnotateReply),
		Label:     core.GetAPMessageCommonFieldAsString(m, "Label"),
		Text:      text,
		Name:      "annotation",
		Schema:    llmAnswerSchema,
		MaxTokens: 1536,
	}, &answer)
	if err != nil {
		state.Say(false, text, "LLM annotator: no answer: %v", err)
		if errors.Is(err, core.ErrNotAsked) {
			return m, nil
		}
		return m, err
	}
	answer.Clean(text)
	if answer == (LLMAnswer{}) {
		return m, nil
	}
	added := core.FormatAsAPMessage(answer, a.Name())
	// An extracted value the message did not state is left out.
	for key, value := range added {
		if strings.Contains(key, "Extracted.") && value == "" {
			delete(added, key)
		}
	}
	core.SelectFields(added, a.SelectedFields)
	var shown []string
	for _, key := range slices.Sorted(maps.Keys(added)) {
		if name, ok := strings.CutPrefix(key, core.ACARSProcessorPrefix); ok {
			shown = append(shown, fmt.Sprintf("  %s: %#v", name, added[key]))
		}
	}
	state.Say(false, text, "LLM annotator:\n%s", strings.Join(shown, "\n"))
	return core.MergeAPMessages(m, added), nil
}
