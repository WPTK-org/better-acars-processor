package filters_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestImpossibleFilterSettings(t *testing.T) {
	for builtin, want := range map[string]string{
		"{Invert: true}":                                                      "sets no check",
		"{FilterOnFailure: true}":                                             "sets no check",
		"{Labels: []}":                                                        "Labels: the list is empty",
		"{RequireAllTerms: []}":                                               "RequireAllTerms: the list is empty",
		"{RequireAllRegexMatches: []}":                                        "RequireAllRegexMatches: the list is empty",
		"{RequireTerms: {Count: 1}}":                                          "RequireTerms: Terms is empty",
		"{RequireTerms: {Terms: [a]}}":                                        "RequireTerms: Count is 0, it must be from 1 to 1",
		"{RequireRegexMatches: {Count: 3, Terms: [a, b]}}":                    "RequireRegexMatches: Count is 3, it must be from 1 to 2",
		"{PreviousMessageSimilarity: {MaximumLookBehind: 5}}":                 "Similarity is 0",
		"{PreviousMessageSimilarity: {Similarity: 1.5}}":                      "Similarity is 1.5",
		"{PreviousMessageSimilarity: {Similarity: 1, MaximumLookBehind: -1}}": "MaximumLookBehind: -1 is negative",
		"{DictionaryPhraseLengthMinimum: -1}":                                 "DictionaryPhraseLengthMinimum: -1 is negative",
		"{BelowDistanceNm: -1}":                                               "BelowDistanceNm: -1 is negative",
		"{Frequency: -1}":                                                     "Frequency: -1 is negative",
	} {
		testutil.UseConfig(t, config.Config{})
		old, oldRegexes := core.ConfigFilePath, core.CompiledRegexes
		t.Cleanup(func() { core.ConfigFilePath, core.CompiledRegexes = old, oldRegexes })
		core.ConfigFilePath, core.CompiledRegexes = testutil.WriteConfig(t, "Steps:\n  - Filter: {Builtin: "+builtin+"}\n"), core.PrecompiledRegex{}
		_, err := config.LoadConfig()
		if err == nil || !strings.Contains(err.Error(), "step 1: ") || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error = %v, want %q", builtin, err, want)
		}
	}
}

// A signal level of 0 is a threshold like any other.
func TestZeroSignalThreshold(t *testing.T) {
	c := testutil.LoadTestConfig(t, testutil.WriteConfig(t, "Steps:\n  - Filter: {Builtin: {AboveSignaldB: 0}}\n"))
	level := core.APMessage{core.ACARSProcessorPrefix + filters.SignalField: -5.0}
	if filtered, _, err := c.Steps[0].Filter.Builtin.Filter(nil, level); err != nil || !filtered {
		t.Errorf("filtered %t, %v: -5 is below the threshold of 0", filtered, err)
	}
}
