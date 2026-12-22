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

func BenchmarkDictionaryPhrase(b *testing.B) {
	for b.Loop() {
		LongestDictionaryWordPhraseLength("zzzqx one two three four zzzqx qqqzv five six")
	}
}
