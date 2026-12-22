package main

import "testing"

// A word that is not in the dictionary ends the phrase, even when the phrase
// before it was not the longest.
func TestDictionaryPhraseResets(t *testing.T) {
	for text, want := range map[string]int64{
		"one two three four zzzqx five six zzzqx seven eight nine": 4,
		"one two zzzqx three zzzqx four":                           2,
		"zzzqx one two three":                                      3,
		"ONE TWO zzzqx":                                            2,
	} {
		if got, reason := LongestDictionaryWordPhraseLength(text); got != want {
			t.Errorf("%q = %d (%s), want %d", text, got, reason, want)
		}
	}
}

// Messages are often laid out in lines and columns.
func TestDictionaryPhraseAcrossLines(t *testing.T) {
	m := APMessage{ACARSProcessorPrefix + "MessageText": "WE NEED\r\nA WHEELCHAIR"}
	checkFilters(t, map[string]filterCase{"lines": {BuiltinFilter{DictionaryPhraseLengthMinimum: 3}, m, false}})
	for _, s := range []string{"WE NEED\nA CHAIR", "WE NEED\rA CHAIR", "WE\tNEED\tA\tCHAIR"} {
		if got, reason := LongestDictionaryWordPhraseLength(s); got != 4 {
			t.Errorf("%q = %d (%s), want 4", s, got, reason)
		}
	}
}

func BenchmarkDictionaryPhrase(b *testing.B) {
	for b.Loop() {
		LongestDictionaryWordPhraseLength("zzzqx one two three four zzzqx qqqzv five six")
	}
}
