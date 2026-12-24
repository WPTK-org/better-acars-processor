package filters

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// WordAlert is a set of words to look for in the text of a message.
type WordAlert struct {
	// Words or phrases to find as whole words, whatever their case. Characters such as / - and + mean themselves.
	Words []string `json:",omitempty" default:"[smoke,A/C]"`
	// Built-in word lists to add to Words: emergency, medical, diversion or maintenance.
	Packs []string `json:",omitempty" jsonschema:"enum=emergency,enum=medical,enum=diversion,enum=maintenance"`
	// Regular expressions, matched as written. Start one with (?i) to ignore case.
	Regexes []string `json:",omitempty"`
	// Do not look in messages with these labels.
	SkipLabels []string `json:",omitempty" default:"[H1]"`
	// Phrases to leave out of the text before looking, such as no smoking. Matched like Words.
	ExcludePhrases []string `json:",omitempty" default:"[no smoking]"`
}

// The built-in word lists. They are a starting point, not a complete list of
// how crews write these things.
var keywordPacks = map[string][]string{
	"emergency": {"MAYDAY", "PAN PAN", "PAN-PAN", "EMERGENCY", "EMERG", "DECLARING", "SQUAWK 7700", "SQUAWKING 7700"},
	"medical": {"MEDICAL", "MEDLINK", "MEDAIRE", "DOCTOR", "PARAMEDIC", "PARAMEDICS", "AMBULANCE", "UNCONSCIOUS",
		"UNRESPONSIVE", "SEIZURE", "CARDIAC", "HEART ATTACK", "CHEST PAIN", "CHEST PAINS", "STROKE", "ILL PAX",
		"ILL PASSENGER", "SICK PAX", "SICK PASSENGER", "FAINTED", "PASSED OUT", "NOT BREATHING", "INJURY", "INJURED"},
	"diversion": {"DIVERT", "DIVERTING", "DIVERTED", "DIVERSION", "UNSCHEDULED LANDING", "RETURN TO GATE",
		"RETURNING TO GATE", "RETURN TO FIELD", "AIR TURNBACK", "TURNBACK"},
	"maintenance": {"MAINT", "MAINTENANCE", "MTC", "MX", "INOP", "INOPERATIVE", "DEFECT", "WRITE UP", "WRITEUP",
		"LOGBOOK", "MEL", "AOG", "DEFERRED", "FAULT", "LEAK", "BROKEN"},
}

// Compiled terms by their text.
var termPatterns sync.Map

// termPattern finds term whatever its case and however its words are spaced.
func termPattern(term string) *regexp.Regexp {
	if exp, ok := termPatterns.Load(term); ok {
		return exp.(*regexp.Regexp)
	}
	parts := strings.Fields(term)
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	exp := regexp.MustCompile(`(?i)` + strings.Join(parts, `\s+`))
	termPatterns.Store(term, exp)
	return exp
}

func wordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// wholeWords is where term is in text with no letter, digit or underscore next
// to it, which is what ACARS Hub calls a whole word.
func wholeWords(text, term string) (found [][2]int) {
	exp := termPattern(term)
	for from := 0; from < len(text); {
		at := exp.FindStringIndex(text[from:])
		if at == nil {
			break
		}
		start, end := from+at[0], from+at[1]
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if !wordRune(before) && !wordRune(after) {
			found = append(found, [2]int{start, end})
			from = end
			continue
		}
		_, size := utf8.DecodeRuneInString(text[start:])
		from = start + size
	}
	return found
}

// without removes every whole-word occurrence of the phrases from text.
func without(text string, phrases []string) string {
	for _, phrase := range phrases {
		var rest strings.Builder
		from := 0
		for _, at := range wholeWords(text, phrase) {
			// A separator stays, so that the words around do not join.
			rest.WriteString(text[from:at[0]])
			rest.WriteByte(0)
			from = at[1]
		}
		rest.WriteString(text[from:])
		text = rest.String()
	}
	return text
}

// Match returns what of the alert is in a message, or "".
func (a WordAlert) Match(label, text string) (string, error) {
	if core.HasLabel(a.SkipLabels, label) {
		return "", nil
	}
	text = without(text, a.ExcludePhrases)
	terms := a.Words
	for _, pack := range a.Packs {
		terms = slices.Concat(terms, keywordPacks[pack])
	}
	for _, term := range terms {
		if len(wholeWords(text, term)) > 0 {
			return term, nil
		}
	}
	for _, pattern := range a.Regexes {
		exp := core.CompiledRegexes[pattern]
		if exp == nil {
			return "", fmt.Errorf("regex %q was not compiled", pattern)
		}
		if exp.MatchString(text) {
			return pattern, nil
		}
	}
	return "", nil
}

// check reports an alert that cannot do what it says.
func (a WordAlert) check() error {
	if len(a.Words)+len(a.Packs)+len(a.Regexes) == 0 {
		return errors.New("the Words, Packs and Regexes of a word alert are all empty")
	}
	for _, pack := range a.Packs {
		if keywordPacks[pack] == nil {
			return fmt.Errorf("there is no pack %q, use one of %s", pack, strings.Join(slices.Sorted(maps.Keys(keywordPacks)), ", "))
		}
	}
	if err := core.CheckLabels(a.SkipLabels); err != nil {
		return fmt.Errorf("SkipLabels: %w", err)
	}
	blank := func(s string) bool { return strings.TrimSpace(s) == "" }
	if slices.ContainsFunc(a.Words, blank) || slices.ContainsFunc(a.ExcludePhrases, blank) || slices.Contains(a.Regexes, "") {
		return errors.New("an entry is empty")
	}
	return nil
}

func init() {
	BuiltinFilterFunctions["WordAlerts"] = func(f BuiltinFilter, m core.APMessage) (bool, string, error) {
		label := core.GetAPMessageCommonFieldAsString(m, "Label")
		text := core.GetAPMessageCommonFieldAsString(m, "MessageText")
		for _, alert := range f.WordAlerts {
			found, err := alert.Match(label, text)
			if err != nil {
				return false, "", err
			}
			if found != "" {
				return false, "", nil
			}
		}
		return true, "", nil
	}
}
