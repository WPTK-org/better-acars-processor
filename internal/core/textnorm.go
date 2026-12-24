package core

import (
	"fmt"
	"strings"
	"sync"
	"unicode"

	"github.com/tidwall/words"
)

// normalizeText gives text one kind of line ending and no control characters
// but line breaks and tabs, without space around it. Messages are cleaned with
// it when received; the filters use it again for what was stored before that.
func normalized(s string) (text, original string) {
	if text = NormalizeText(s); text != s {
		original = s
	}
	return text, original
}

// lineEndings is made once: a similarity check normalizes up to 1,000 texts.
var lineEndings = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func NormalizeText(s string) string {
	s = lineEndings.Replace(s)
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// The dictionary as a set of lower-case words, built on first use.
var dictionary = sync.OnceValue(func() map[string]struct{} {
	set := make(map[string]struct{}, len(words.Words))
	for _, word := range words.Words {
		set[strings.ToLower(word)] = struct{}{}
	}
	return set
})

// Reads the string and finds the longest unbroken chain of dictionary words.
func LongestDictionaryWordPhraseLength(messageText string) (wc int64, reason string) {
	// Split on space and comma as those are both used in real messages.
	wordSlice := strings.FieldsFunc(messageText, SplitOnCommonWordSeparators)
	var start, bestStart, bestEnd int
	for idx, word := range wordSlice {
		if _, found := dictionary()[strings.ToLower(word)]; !found {
			start = idx + 1
			continue
		}
		if idx+1-start > bestEnd-bestStart {
			bestStart, bestEnd = start, idx+1
		}
	}

	wc = int64(bestEnd - bestStart)
	reason = fmt.Sprintf("message had %d consecutive dictionary words in it", wc)
	if wc > 0 {
		// This follows the string above so the period is intentional.
		reason = reason + fmt.Sprintf(". longest dictionary word phrase found: %s", strings.Join(wordSlice[bestStart:bestEnd], " "))
	}
	return wc, reason
}

func SplitOnCommonWordSeparators(r rune) bool {
	return r == ' ' || r == ',' || r == '.' || r == '\r' || r == '\n' || r == '\t'
}
