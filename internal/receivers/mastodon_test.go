package receivers_test

import (
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestMastodonStatusIsCut(t *testing.T) {
	link := "https://example.com/" + strings.Repeat("q", 700)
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
		f := testutil.NewFakeServer(t)
		mr := receivers.MastodonReceiver{Server: f.URL, MaxCharacters: tc.limit, PostGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}`}
		if err := testutil.Send(mr, core.NewStore(), core.APMessage{core.ACARSProcessorPrefix + "MessageText": tc.text}); err != nil {
			t.Fatal(err)
		}
		form, err := url.ParseQuery(testutil.OnlyRequest(t, f).Body)
		if err != nil {
			t.Fatal(err)
		}
		if got := form.Get("status"); got != tc.want {
			t.Errorf("%s: %d characters: %q", name, utf8.RuneCountInString(got), got)
		}
	}
}

// GoToSocial and Pleroma name statuses with letters; nothing else gets into the
// path.
func TestMastodonDeleteIDs(t *testing.T) {
	f := testutil.NewFakeServer(t)
	mr := receivers.MastodonReceiver{Server: f.URL, AccessToken: "made-up"}
	for id, ok := range map[string]bool{
		"113": true, "01HZX4K9QJ7C2M8N5P3R6T0VWY": true, "AbC9zkQ": true,
		"": false, "../1": false, "1/2": false, "a?b": false,
	} {
		if err := mr.Delete(nil, id); (err == nil) != ok {
			t.Errorf("%q: %v", id, err)
		}
	}
}
