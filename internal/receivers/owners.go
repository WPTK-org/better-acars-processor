package receivers

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// What a company's name may end in and be written without.
var companyEnding = regexp.MustCompile(`(?i)([\s,.]+(L\.?L\.?C|L\.?L\.?P|L\.?P|P\.?L\.?C|INC|LTD|CORP|CO|GMBH|TRUSTEE)\b\.?)+[\s,.]*$`)

// What may be between the words of a name.
var betweenWords = regexp.MustCompile(`[^\p{L}\p{N}]+`)

// ownerPatterns matches each of the names, whatever their case and whatever is
// between their words.
func ownerPatterns(names []string) (patterns []*regexp.Regexp) {
	var seen []string
	for _, name := range names {
		for _, form := range []string{name, companyEnding.ReplaceAllString(name, "")} {
			words := slices.DeleteFunc(betweenWords.Split(form, -1), func(word string) bool { return word == "" })
			// Less than three characters would hide far more than a name.
			if len(strings.Join(words, "")) < 3 {
				continue
			}
			for i, word := range words {
				words[i] = regexp.QuoteMeta(word)
			}
			pattern := `(?i)` + strings.Join(words, `[^\p{L}\p{N}]+`)
			if !slices.Contains(seen, pattern) {
				seen = append(seen, pattern)
				patterns = append(patterns, regexp.MustCompile(pattern))
			}
		}
	}
	return patterns
}

func inWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// ownerSpans is where text spells any of the names as words of their own. Each
// is looked for in the whole text, so that hiding one cannot leave part of
// another that shares a word with it.
func ownerSpans(text string, patterns []*regexp.Regexp) (spans []span) {
	for _, exp := range patterns {
		for _, at := range exp.FindAllStringIndex(text, -1) {
			before, _ := utf8.DecodeLastRuneInString(text[:at[0]])
			after, _ := utf8.DecodeRuneInString(text[at[1]:])
			if !inWord(before) && !inWord(after) {
				spans = append(spans, span{at[0], at[1]})
			}
		}
	}
	return spans
}

// watchlistNotes are what a watchlist says about an aircraft in words of its
// own, which often name the owner in another way. No pattern finds that, and a
// tag is no name to look for in the text.
var watchlistNotes = []string{"WatchlistAnnotator.Tag1", "WatchlistAnnotator.Tag2", "WatchlistAnnotator.Tag3", "WatchlistAnnotator.Link"}

// maskOwners hides the owner and operator names in m, which is the caller's own
// copy: the fields that hold one, and known and theirs wherever else a text
// spells them. A link with one is emptied, as a part taken out would break it.
func maskOwners(m core.APMessage, known []string) {
	// known is shared with the other receivers of the step.
	known = slices.Clone(known)
	for _, id := range core.Identities(m) {
		known = append(known, id.Owner)
	}
	patterns := ownerPatterns(known)
	for field, value := range m {
		text, ok := value.(string)
		switch {
		case !ok || text == "":
		case core.IsOwnerField(field):
			m[field] = Redacted
		case slices.Contains(watchlistNotes, field):
			m[field] = ""
		case strings.HasSuffix(field, "Link"):
			// A link may hold the message text or a name, escaped.
			if plain, err := url.QueryUnescape(text); err != nil || len(ownerSpans(plain, patterns)) > 0 {
				m[field] = ""
			}
		default:
			m[field] = hide(text, ownerSpans(text, patterns))
		}
	}
}
