package main

import (
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestMastodonStatusIsCut(t *testing.T) {
	link := "https://example.invalid/" + strings.Repeat("q", 700)
	for name, tc := range map[string]struct {
		limit      int
		text, want string
	}{
		"short":           {0, "made up", "made up"},
		"default limit":   {0, strings.Repeat("é", 600), strings.Repeat("é", 499) + "…"},
		"set limit":       {10, strings.Repeat("a", 20), strings.Repeat("a", 9) + "…"},
		"a link is 23":    {0, "see " + link, "see " + link},
		"links not split": {20, "made up " + link, "made up …"},
	} {
		f := newFakeServer(t)
		mr := MastodonReceiver{Server: f.URL, MaxCharacters: tc.limit, PostGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}`}
		if err := send(mr, newStore(), APMessage{ACARSProcessorPrefix + "MessageText": tc.text}); err != nil {
			t.Fatal(err)
		}
		form, err := url.ParseQuery(onlyRequest(t, f).Body)
		if err != nil {
			t.Fatal(err)
		}
		if got := form.Get("status"); got != tc.want {
			t.Errorf("%s: %d characters: %q", name, utf8.RuneCountInString(got), got)
		}
	}
}
