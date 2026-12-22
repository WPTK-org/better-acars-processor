package core_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// checkLabel runs one message through the fields. want lines must be in the
// translation; none means it must not be translated.
func checkLabel(t *testing.T, label, text string, fields map[string]any, want ...string) {
	t.Helper()
	d := core.Translate(label, text, core.FromAircraft, "")
	if len(want) == 0 {
		if d.Translation == core.TranslationDone {
			t.Errorf("label %s %q was translated:\n%s", label, text, d.Text)
		}
		return
	}
	for _, line := range want {
		if d.Translation != core.TranslationDone || !strings.Contains(d.Text, line) {
			t.Errorf("label %s %q lacks %q: %s\n%s", label, text, line, d.Translation, d.Text)
		}
	}
	m := core.APMessage{}
	core.AddDecoding(m, d)
	common(t, m, fields)
}

func TestLabel18(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	checkLabel(t, "18", "010203,N999ZZ/XX0001,N3130.00 W08115.00,112246,16041,370,271132",
		map[string]any{"DecodedLatitude": 31.5, "DecodedLongitude": -81.25, "DecodedPositionSource": "label 18"},
		"Time: 01:02:03 UTC", "Flight: XX0001", "31.500 N, 81.250 W")
	for _, other := range []string{
		"010203,N999ZZ/XX0001,N3160.00 W08115.00,1,2,3,4",
		"010203,N999ZZ/XX0001,N9930.00 W08115.00,1,2,3,4",
		"250203,N999ZZ/XX0001,N3130.00 W08115.00,1,2,3,4",
		"(2/ABC",
	} {
		checkLabel(t, "18", other, nil)
	}
}

func TestLabel32(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	checkLabel(t, "32", "010232 KAAA KBBB8\r\n/FN 0001\r\n         27L          ",
		map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"},
		"Flight Number: 0001", "Destination Runway: 27L")
	// 63 is no runway, and two fields are not one.
	for _, line := range []string{"  63  ", "  27   30  "} {
		d := core.Translate("32", "010232 KAAA KBBB8\r\n/FN 0001\r\n"+line, "", "")
		if d.Translation != core.TranslationDone || strings.Contains(d.Text, "Runway") {
			t.Errorf("%q: %s", line, d.Text)
		}
	}
	checkLabel(t, "32", "33,I,,2,AAA,182571,-576397,1018,69", nil)
}

func TestLabel39(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for _, text := range []string{
		"010239 KAAA KBBB7\r\n/FN 0001\r\n2250          \r\n/TCI     ",
		"010239 KAAA KBBB7\r\n2250          \r\n/TCI [  ]",
	} {
		checkLabel(t, "39", text, map[string]any{"DestinationAirport": "KBBB"}, "Time, probably the estimated arrival: 22:50 UTC")
	}
	checkLabel(t, "39", "010239 KAAA KBBB7\r\n9999 ", nil)
}

func TestLabel19(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	checkLabel(t, "19", "POS >ABCDE /1819/13597/FL360/273051", nil,
		"Waypoint: ABCDE", "Time: 18:19 UTC", "Flight Level: 360", "Wind: 273 degrees at 51 knots")
	for _, other := range []string{"POS ABCDE /2519/13597/FL360/273051", "POS ABCDE /1819/13597/FL360/999051", "ETA\r\nDEP KAAA"} {
		checkLabel(t, "19", other, nil)
	}
}

func TestLabel4R(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	checkLabel(t, "4R", "C32AA1         1OSAFL XX1097/15/16 AAA BBB 106 0230Z 270/0062/0012 1     ",
		map[string]any{"DepartureAirport": "AAA", "DestinationAirport": "BBB"}, "Flight: XX1097")
	checkLabel(t, "4R", "C311           2MADE UP WORDS\rAND MORE\r\r\r", nil, "Crew Message:\nMADE UP WORDS\nAND MORE")
	checkLabel(t, "4R", "C318Q1A0001    1MADE UP WORDS", nil, "MADE UP WORDS")
	checkLabel(t, "4R", "C311           2\r\r", nil)
	checkLabel(t, "4R", "C99 SOMETHING", nil)
}
