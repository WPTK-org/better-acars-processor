package receivers_test

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestDiscordFieldList(t *testing.T) {
	p := core.ACARSProcessorPrefix
	content := testutil.DiscordPayloadOf(t, receivers.DiscordReceiver{FormatTimestamps: true}, core.APMessage{
		p + "Empty": "", p + "Nothing": nil, p + "Zero": 0,
		p + "Label":                           "a ``` b",
		"ACARSMessage.Timestamp":              1766300002.9,
		p + "UnixTimestampMs":                 int64(1766300002900),
		"ADSBExchangeAnnotator.SomeTimestamp": 1766300002.5,
	}).Content
	for _, want := range []string{
		"**" + p + "Zero**: 0\n",
		"**ACARSMessage.Timestamp**: <t:1766300002:R>",
		"UnixTimestampMs**: 1766300002900",
		"SomeTimestamp**: 1766300002.5",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("content lacks %q: %s", want, content)
		}
	}
	for _, not := range []string{"Empty", "Nothing", "```", "e+09"} {
		if strings.Contains(content, not) {
			t.Errorf("content has %q: %s", not, content)
		}
	}
	// The common fields come before the source's own.
	if strings.Index(content, p) > strings.Index(content, "ACARSMessage.") {
		t.Errorf("order: %s", content)
	}
}

// A list too long for a plain message loses the source's own copies, not the
// common fields.
func TestDiscordLongFieldListKeepsCommonFields(t *testing.T) {
	m := core.APMessage{core.ACARSProcessorPrefix + "TrackingLink": "https://example.invalid/track"}
	for i := range 100 {
		m["ACARSMessage.Field"+strconv.Itoa(100+i)] = strings.Repeat("x", 40)
	}
	got := testutil.DiscordPayloadOf(t, receivers.DiscordReceiver{}, m).Content
	if utf8.RuneCountInString(got) > receivers.MaxContent || !strings.Contains(got, "[Tracking](https://example.invalid/track)") {
		t.Errorf("content = %q", got)
	}
}

func TestADSBExchangeTimeIsInSeconds(t *testing.T) {
	got := testutil.Annotate(t, annotators.ADSBExchangeAnnotator{APIKey: "made-up"}, `{"now":1750000000123,"ac":[{}]}`)
	if got["ADSBExchangeAnnotator.APITimestamp"] != int64(1750000000) {
		t.Errorf("APITimestamp = %v", got["ADSBExchangeAnnotator.APITimestamp"])
	}
}

// An old field name still colors the embed for one release, though the list of
// fields shows the value once.
func TestDiscordColorByOldFieldName(t *testing.T) {
	p := core.ACARSProcessorPrefix
	m := core.APMessage{p + "SignalLeveldB": 42.0, "Tar1090Annotator.GroundSpeedKnots": 250.0}
	core.AddOldNames(m)
	for name, tc := range map[string]struct {
		receiver receivers.DiscordReceiver
		want     int
	}{
		"gradient": {receivers.DiscordReceiver{EmbedColorGradientField: p + "SignalLeveldBm"}, core.RgbForInt(42, nil)},
		"facet":    {receivers.DiscordReceiver{EmbedColorFacetFields: []string{"Tar1090Annotator.GsFIXME"}}, core.RgbForString("250")},
	} {
		tc.receiver.Embed = true
		got := testutil.DiscordPayloadOf(t, tc.receiver, m).Embeds[0]
		if got.Color != tc.want {
			t.Errorf("%s: color = %d, want %d", name, got.Color, tc.want)
		}
		if strings.Contains(got.Description, "SignalLeveldBm") || strings.Contains(got.Description, "GsFIXME") {
			t.Errorf("%s: old name listed: %s", name, got.Description)
		}
	}
}
