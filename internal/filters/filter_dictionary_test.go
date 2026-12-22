package filters_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// A word that is not in the dictionary ends the phrase, even when the phrase
// before it was not the longest.
func TestDictionaryPhraseResets(t *testing.T) {
	for text, want := range map[string]int64{
		"one two three four zzzqx five six zzzqx seven eight nine": 4,
		"one two zzzqx three zzzqx four":                           2,
		"zzzqx one two three":                                      3,
		"ONE TWO zzzqx":                                            2,
	} {
		if got, reason := core.LongestDictionaryWordPhraseLength(text); got != want {
			t.Errorf("%q = %d (%s), want %d", text, got, reason, want)
		}
	}
}

// Messages are often laid out in lines and columns.
func TestDictionaryPhraseAcrossLines(t *testing.T) {
	m := core.APMessage{core.ACARSProcessorPrefix + "MessageText": "WE NEED\r\nA WHEELCHAIR"}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{"lines": {Filter: filters.BuiltinFilter{DictionaryPhraseLengthMinimum: 3}, M: m, Want: false}})
	for _, s := range []string{"WE NEED\nA CHAIR", "WE NEED\rA CHAIR", "WE\tNEED\tA\tCHAIR"} {
		if got, reason := core.LongestDictionaryWordPhraseLength(s); got != 4 {
			t.Errorf("%q = %d (%s), want 4", s, got, reason)
		}
	}
}

func BenchmarkDictionaryPhrase(b *testing.B) {
	for b.Loop() {
		core.LongestDictionaryWordPhraseLength("zzzqx one two three four zzzqx qqqzv five six")
	}
}
