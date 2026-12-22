package receivers

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// What a company's name may end in and be written without.
var companyEnding = regexp.MustCompile(`(?i)([\s,.]+(INC|LLC|LTD|CORP|CO|LP|LLP|PLC|GMBH|TRUSTEE)\b\.?)+\s*$`)

// What may be between the words of a name.
var betweenWords = regexp.MustCompile(`[^\p{L}\p{N}]+`)

// ownerPattern matches any of the names, whatever their case and whatever is
// between their words. nil when there is none to match.
func ownerPattern(names []string) *regexp.Regexp {
	var patterns []string
	for _, name := range names {
		for _, form := range []string{name, companyEnding.ReplaceAllString(name, "")} {
			var words []string
			for _, word := range betweenWords.Split(form, -1) {
				if word != "" {
					words = append(words, regexp.QuoteMeta(word))
				}
			}
			// Less than three characters would hide far more than a name.
			if len(strings.Join(words, "")) >= 3 {
				patterns = append(patterns, strings.Join(words, `[^\p{L}\p{N}]+`))
			}
		}
	}
	if len(patterns) == 0 {
		return nil
	}
	exp := regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?P<hide>` + strings.Join(patterns, "|") + `)(?:$|[^\p{L}\p{N}])`)
	// The longest of the forms that start at one place.
	exp.Longest()
	return exp
}

// maskOwners hides the owner and operator names in m, which is the caller's own
// copy: the fields that hold one, and known and theirs wherever else a text
// spells them.
func maskOwners(m core.APMessage, known []string) {
	for _, id := range core.Identities(m) {
		known = append(known, id.Owner)
	}
	exp := ownerPattern(known)
	for field, value := range m {
		text, ok := value.(string)
		switch {
		case !ok || text == "":
		case core.IsOwnerField(field):
			m[field] = Redacted
		case exp == nil:
		case strings.HasSuffix(field, ".TranslateLink"):
			// The message text again, escaped.
			if plain, err := url.QueryUnescape(text); err != nil || exp.MatchString(plain) {
				m[field] = ""
			}
		default:
			// Twice, as one name's end is the next one's start.
			text = hide(text, find(text, exp))
			m[field] = hide(text, find(text, exp))
		}
	}
}
