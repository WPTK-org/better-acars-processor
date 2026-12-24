package filters

import (
	"fmt"
	"slices"
	"strings"
)

// Doubts says what in the filter cannot do what it looks like, and is not refused by
// CheckFilter: such a config started before.
func (f BuiltinFilter) Doubts() (doubts []string) {
	// A pair that no value passes. An option turned around by Invert passes what it
	// would drop, so then it is a pair that leaves a range between them.
	pair := func(value, above, below string, low, high any, set, outside, inside bool) {
		switch {
		case set && !f.Invert && outside:
			doubts = append(doubts, fmt.Sprintf("no %s passes both %s: %v and %s: %v", value, above, low, below, high))
		case set && f.Invert && inside:
			doubts = append(doubts, fmt.Sprintf("with Invert, no %s passes both %s: %v and %s: %v", value, above, low, below, high))
		}
	}
	distance := func(unit string, low, high float64) {
		pair("distance", "AboveDistance"+unit, "BelowDistance"+unit, low, high, low != 0 && high != 0, low > high, low <= high)
	}
	distance("Nm", f.AboveDistanceNm, f.BelowDistanceNm)
	distance("Mi", f.AboveDistanceMi, f.BelowDistanceMi)
	if low, high := f.AboveSignaldB, f.BelowSignaldB; low != nil && high != nil {
		pair("level", "AboveSignaldB", "BelowSignaldB", *low, *high, true, *low > *high, *low <= *high)
	}
	// Whole numbers, and the limits themselves do not pass.
	low, high := f.LLMProcessedNumberAbove, f.LLMProcessedNumberBelow
	pair("number", "LLMProcessedNumberAbove", "LLMProcessedNumberBelow", low, high, low != 0 && high != 0, low+1 >= high, low < high)

	for _, list := range []struct {
		name    string
		entries []string
	}{
		{"RequireAllTerms", f.RequireAllTerms},
		{"RequireTerms", f.RequireTerms.Terms},
		{"RequireAllRegexMatches", f.RequireAllRegexMatches},
		{"RequireRegexMatches", f.RequireRegexMatches.Terms},
	} {
		if slices.Contains(list.entries, "") {
			doubts = append(doubts, list.name+" has an empty entry, which is in every text")
		}
	}
	if slices.ContainsFunc(f.Labels, func(l string) bool { return strings.TrimSpace(l) == "" }) {
		doubts = append(doubts, "Labels has an empty entry, which is only the label of a message without one")
	}
	return doubts
}
