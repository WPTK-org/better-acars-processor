package filters_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
)

func someTerms(terms ...string) (f filters.BuiltinFilter) {
	f.RequireTerms.Count, f.RequireTerms.Terms = 1, terms
	return f
}

func somePatterns(patterns ...string) (f filters.BuiltinFilter) {
	f.RequireAllRegexMatches = patterns
	f.RequireRegexMatches.Count, f.RequireRegexMatches.Terms = 1, patterns
	return f
}

// Settings that no message can pass, or that every one does, are warned of. They
// are not refused: a config of v2 that has one starts.
func TestSettingsThatCannotDoWhatTheySay(t *testing.T) {
	p := core.ACARSProcessorPrefix
	for name, c := range map[string]struct {
		filter filters.BuiltinFilter
		want   []string
	}{
		"a range":              {filters.BuiltinFilter{AboveDistanceNm: 50, BelowDistanceNm: 100, AboveSignaldB: new(-30.0), BelowSignaldB: new(-30.0), LLMProcessedNumberAbove: 10, LLMProcessedNumberBelow: 12}, nil},
		"one side":             {filters.BuiltinFilter{AboveDistanceNm: 100, BelowDistanceMi: 50, BelowSignaldB: new(-30.0), LLMProcessedNumberAbove: 10}, nil},
		"nautical miles":       {filters.BuiltinFilter{AboveDistanceNm: 100, BelowDistanceNm: 50}, []string{"no distance passes both AboveDistanceNm: 100 and BelowDistanceNm: 50"}},
		"miles":                {filters.BuiltinFilter{AboveDistanceMi: 100.5, BelowDistanceMi: 50}, []string{"no distance passes both AboveDistanceMi: 100.5 and BelowDistanceMi: 50"}},
		"signal":               {filters.BuiltinFilter{AboveSignaldB: new(0.0), BelowSignaldB: new(-30.0)}, []string{"no level passes both AboveSignaldB: 0 and BelowSignaldB: -30"}},
		"the model's number":   {filters.BuiltinFilter{LLMProcessedNumberAbove: 10, LLMProcessedNumberBelow: 11}, []string{"no number passes both LLMProcessedNumberAbove: 10 and LLMProcessedNumberBelow: 11"}},
		"outside a range":      {filters.BuiltinFilter{AboveDistanceNm: 100, BelowDistanceNm: 50, Invert: true}, nil},
		"a range, inverted":    {filters.BuiltinFilter{AboveDistanceNm: 50, BelowDistanceNm: 100, Invert: true}, []string{"with Invert, no distance passes both AboveDistanceNm: 50 and BelowDistanceNm: 100"}},
		"the number, inverted": {filters.BuiltinFilter{LLMProcessedNumberAbove: 10, LLMProcessedNumberBelow: 10, Invert: true}, nil},
		"terms":                {filters.BuiltinFilter{RequireAllTerms: []string{"A", "", " "}}, []string{"RequireAllTerms has an empty entry, which is in every text"}},
		"some terms":           {someTerms(""), []string{"RequireTerms has an empty entry, which is in every text"}},
		"patterns":             {somePatterns("A", ""), []string{"RequireAllRegexMatches has an empty entry, which is in every text", "RequireRegexMatches has an empty entry, which is in every text"}},
		"labels":               {filters.BuiltinFilter{Labels: []string{"H1", " "}}, []string{"Labels has an empty entry, which is only the label of a message without one"}},
	} {
		if got := c.filter.Doubts(); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		// What is said of a pair is so: no value passes.
		if len(c.want) == 0 || !strings.Contains(c.want[0], "passes both") {
			continue
		}
		// 0 is a message without the value, which passes.
		for value := 1.0; value <= 200; value += 0.5 {
			m := core.APMessage{p + "AircraftDistanceNm": value, p + "AircraftDistanceMi": value, p + "SignalLeveldB": value, p + "LLMProcessedNumber": int64(value)}
			if dropped, _, err := c.filter.Filter(nil, m); !dropped || err != nil {
				t.Errorf("%s: %g passes, %v", name, value, err)
			}
		}
	}
	c := config.Config{Steps: []config.ProcessingStep{{Filter: filters.FilterStep{
		Builtin: filters.BuiltinFilter{Labels: []string{""}},
		Unless:  &filters.BuiltinFilter{AboveDistanceNm: 2, BelowDistanceNm: 1},
	}}}}
	if err := config.CheckOptions(c); err != nil {
		t.Errorf("refused: %v", err)
	}
	warnings := config.StepWarnings(c)
	for _, want := range []string{
		"step 1: Builtin: Labels has an empty entry, which is only the label of a message without one",
		"step 1: Unless: no distance passes both AboveDistanceNm: 2 and BelowDistanceNm: 1",
	} {
		if !slices.Contains(warnings, want) {
			t.Errorf("no %q in %q", want, warnings)
		}
	}
}
