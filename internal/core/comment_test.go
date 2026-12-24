package core_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

func TestCommentIsCutOffALine(t *testing.T) {
	for line, want := range map[string]string{
		"a: b # c":                "a: b ",
		"  - a: {b: 'c # d'} # e": "  - a: {b: 'c # d'} ",
		`- "a # b"`:               `- "a # b"`,
		"a: it's # b":             "a: it's ",
		"a: b#c":                  "a: b#c",
		"  # a # b":               "  ",
		"#":                       "",
		"- # a":                   "- ",
		"a: | # b":                "a: | ",
		"a: # b":                  "a: ",
		`a: "b # c`:               `a: "b # c`,
		"a: b # c\r":              "a: b ",
	} {
		if got := core.WithoutComment(line); got != want {
			t.Errorf("%q: got %q, want %q", line, got, want)
		}
	}
	// A line is read once, however many # are in its text: once for each of these
	// would take minutes.
	long := `a: "` + strings.Repeat(" #", 30_000) + `"`
	if got := core.WithoutComment(long + " # b"); got != long+" " {
		t.Errorf("a line of %d bytes is cut to %d", len(long), len(got))
	}
}
