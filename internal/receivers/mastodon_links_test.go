package receivers

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Only what the server takes for a link counts as 23. Anything else counts as
// written, and never as less than 23, which a short link does.
func TestMastodonLinkCounting(t *testing.T) {
	long := strings.Repeat("q", 100)
	for text, want := range map[string]int{
		"https://example.com/" + long:        23,
		"HTTP://Example.COM:8080/a?b=c#d":    23,
		"https://adsb.lol/?icao=abc123":      23,
		"http://a.co":                        23,
		"see https://example.com/" + long:    4 + 23,
		"https://example.com/" + long + ".":  23 + 1,
		"https://example.com/" + long + "),": 23 + 2,
		"https://example.com…":               23 + 1,
		// A link is only one after a space or at the start.
		"x" + "https://example.com/" + long:                1 + 120,
		"@" + "https://example.com/" + long:                1 + 120,
		"http://tar1090/" + long:                           115,
		"http://192.168.1.2/" + long:                       119,
		"https://example.invalid/" + long:                  124,
		"https://a_b.example.com/" + long:                  124,
		"https://-example.com/" + long:                     121,
		"https://xn--zz.com/" + long:                       119,
		"https://a.b.c.d.example.com/" + long:              128,
		"https://example.com:99999/" + long:                126,
		"https://user@example.com/" + long:                 125,
		"https://example.com.é/" + long:                    122,
		"https://co.uk/" + long:                            114,
		"https://example.com/" + strings.Repeat("q", 4100): 4120,
		// The rest of a link the server may stop short of counts as written.
		"https://example.com/a\"" + long: 23 + 101,
		// Two links run together.
		"https://example.com,https://example.com": 23 + 23,
		"a.example.com": 13,
		// twitter-text takes only t.co/<slug> for a link.
		"https://t.co/?" + long: 114,
		"https://T.co/-" + long: 114,
	} {
		if got := mastodonLength(text); got != want {
			t.Errorf("%.60q: %d, want %d", text, got, want)
		}
	}
}

// Whatever is cut fits.
func TestMastodonCutFits(t *testing.T) {
	for _, text := range []string{
		"http://" + strings.Repeat("a", 600),
		"see https://example.com/abc more " + strings.Repeat("b", 100),
		"https://example.invalid/" + strings.Repeat("q", 100),
		strings.Repeat("https://example.com ", 30),
	} {
		for _, limit := range []int{1, 2, 24, 25, 50, 500} {
			got := fitStatus(text, limit)
			if n := mastodonLength(got); n > limit {
				t.Errorf("limit %d: %d counted (%d characters): %.60q", limit, n, utf8.RuneCountInString(got), got)
			}
		}
	}
}
