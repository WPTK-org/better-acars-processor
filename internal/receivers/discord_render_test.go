package main

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDiscordFieldList(t *testing.T) {
	p := ACARSProcessorPrefix
	content := discordPayloadOf(t, DiscordReceiver{FormatTimestamps: true}, APMessage{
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
	m := APMessage{ACARSProcessorPrefix + "TrackingLink": "https://example.invalid/track"}
	for i := range 100 {
		m["ACARSMessage.Field"+strconv.Itoa(100+i)] = strings.Repeat("x", 40)
	}
	got := discordPayloadOf(t, DiscordReceiver{}, m).Content
	if utf8.RuneCountInString(got) > maxContent || !strings.Contains(got, "[Tracking](https://example.invalid/track)") {
		t.Errorf("content = %q", got)
	}
}

func TestADSBExchangeTimeIsInSeconds(t *testing.T) {
	got := annotate(t, ADSBExchangeAnnotator{APIKey: "made-up"}, `{"now":1750000000123,"ac":[{}]}`)
	if got["ADSBExchangeAnnotator.APITimestamp"] != int64(1750000000) {
		t.Errorf("APITimestamp = %v", got["ADSBExchangeAnnotator.APITimestamp"])
	}
}

// An old field name still colors the embed for one release, though the list of
// fields shows the value once.
func TestDiscordColorByOldFieldName(t *testing.T) {
	p := ACARSProcessorPrefix
	m := APMessage{p + "SignalLeveldB": 42.0, "Tar1090Annotator.GroundSpeedKnots": 250.0}
	addOldNames(m)
	for name, tc := range map[string]struct {
		receiver DiscordReceiver
		want     int
	}{
		"gradient": {DiscordReceiver{EmbedColorGradientField: p + "SignalLeveldBm"}, rgbForInt(42, nil)},
		"facet":    {DiscordReceiver{EmbedColorFacetFields: []string{"Tar1090Annotator.GsFIXME"}}, rgbForString("250")},
	} {
		tc.receiver.Embed = true
		got := discordPayloadOf(t, tc.receiver, m).Embeds[0]
		if got.Color != tc.want {
			t.Errorf("%s: color = %d, want %d", name, got.Color, tc.want)
		}
		if strings.Contains(got.Description, "SignalLeveldBm") || strings.Contains(got.Description, "GsFIXME") {
			t.Errorf("%s: old name listed: %s", name, got.Description)
		}
	}
}
