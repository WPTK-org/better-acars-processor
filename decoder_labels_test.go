package main

import (
	"strings"
	"testing"
)

// checkLabel runs one message through the fields. want lines must be in the
// translation; none means it must not be translated.
func checkLabel(t *testing.T, label, text string, fields map[string]any, want ...string) {
	t.Helper()
	d := translate(label, text, fromAircraft, "")
	if len(want) == 0 {
		if d.translation == translationDone {
			t.Errorf("label %s %q was translated:\n%s", label, text, d.text)
		}
		return
	}
	for _, line := range want {
		if d.translation != translationDone || !strings.Contains(d.text, line) {
			t.Errorf("label %s %q lacks %q: %s\n%s", label, text, line, d.translation, d.text)
		}
	}
	m := APMessage{}
	addDecoding(m, d)
	common(t, m, fields)
}

func TestLabel18(t *testing.T) {
	useConfig(t, Config{})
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
