package core_test

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Messages that the Airframes decoder reads, for the tests that change them. Every
// one is made up.
var airframesMessages = [][2]string{
	{"20", "POSN30300W081450,AAAAA,010203,330,BBBBB"},
	{"4A", "S30300E081450AAAAA ,010203330BBBBB ,011500,M50,250100,1234"},
	{"4A", "010203,0130, 100,33000,N 30.750,W 81.750"},
	{"4A", "01CLER ABC1/010203KAAAKBBB\r\n+35000250.0- 20.0"},
	{"80", "3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ\r\n/POS N30300W081450/ALT +35000/SAT -50/SWND 100/DWND 270/ETA 0130/FOB 0123/UTC 0102"},
	{"80", "3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ/POS N 31.500W 82.250/ALT 36000/MCH ----/FOB 39/ETA 0601"},
	{"16", "010001/AUTPOS/LLD N303000 W0814500 \r\n/ALT 112048/SAT -050\r\n/WND 270100/TAT -025/TAS 0450/CRZ 0780\r\n/FOB 012345\r\n/DAT 010126/TIM 010203"},
	{"16", "POSA1N30750W 81250,AAAAA  ,010203,330,BBBBB  ,011500,CCCCC  ,M50,25010,1234,5"},
	{"5Z", "/B3 TO DATA REQ    / KAAA KBBB 01 010203 R27L/X"},
	{"44", "00POS01,N30300W081450,350,KAAA,KBBB,0101,0102,0130,005.0"},
	{"44", "00ETA01,N30300W081450,350,KAAA,KBBB,0101,010203,0130,005.0"},
	{"10", "LDR01,001,D,XXX-0000-000,0,N 30.500,W 81.750,35000, 10.0,KAAA,KBBB,KBBB,27L/,/,/,1,0,270,10,,15,,,,0,0,00,,100.0,10.0,110.0,,,"},
	{"H1", h1("POSN30300W081450,ABCDE,120000,350,FGHIJ,121000,KLMNO,M45,27010")},
}

// changedNumbers calls f with every message there is here, with each of its numbers
// in turn as change makes it. The checksum of an H1 message is made again.
func changedNumbers(change func(number string) []string, f func(label, was, text string)) {
	messages := slices.Clone(airframesMessages)
	for _, c := range formTests {
		messages = append(messages, [2]string{c.label, c.text})
	}
	for _, c := range messages {
		label, text := c[0], c[1]
		sum := label == "H1" && strings.HasPrefix(text, "POS")
		if sum {
			text = text[:len(text)-4]
		}
		for _, at := range regexp.MustCompile(`[0-9]+(?:\.[0-9]+)?`).FindAllStringIndex(text, -1) {
			for _, with := range change(text[at[0]:at[1]]) {
				changed := text[:at[0]] + with + text[at[1]:]
				if sum {
					changed = h1(changed)
				}
				f(label, c[1], changed)
			}
		}
	}
}

// decodedFields is what a message's decoding says in its fields.
func decodedFields(m core.APMessage) map[string]string {
	fields := map[string]string{}
	for name, v := range m {
		name = strings.TrimPrefix(name, core.ACARSProcessorPrefix)
		if value := fmt.Sprint(v); value != "" && !slices.Contains([]string{"TranslatedText", "Translation", "ReportType", "DecodedPositionSource"}, name) {
			fields[name] = value
		}
	}
	return fields
}

// impossible is what the fields of m say that no aircraft, runway or clock does, and
// what the words say of an altitude, a temperature or a time that cannot be. A runway
// or a wind that cannot be is left in the words, as the message has it.
func impossible(m core.APMessage) (out []string) {
	between := func(what, value string, least, most float64) {
		if n, err := strconv.ParseFloat(value, 64); err != nil || !(n >= least && n <= most) {
			out = append(out, what+" "+value)
		}
	}
	fields := decodedFields(m)
	for _, r := range []struct {
		name        string
		least, most float64
	}{
		{"DecodedLatitude", -90, 90}, {"DecodedLongitude", -180, 180}, {"DecodedAltitudeFeet", -2000, 60000},
		{"OutsideAirTemperatureC", -90, 60}, {"WindDirectionDegrees", 0, 360}, {"WindSpeedKnots", 0, 300},
	} {
		if v, ok := fields[r.name]; ok {
			between(r.name, v, r.least, r.most)
		}
	}
	for _, name := range []string{"ArrivalRunway", "DepartureRunway"} {
		if v, ok := fields[name]; ok {
			between(name, strings.TrimRight(v, "LRC"), 1, 36)
		}
	}
	for _, name := range []string{"ETA", "GateOutTime", "WheelsOffTime", "WheelsOnTime", "GateInTime"} {
		if v, ok := fields[name]; ok && (len(v) != 4 || v[:2] > "23" || v[2:] > "59") {
			out = append(out, name+" "+v)
		}
	}
	// What the crew wrote is repeated after "Text:", and may have any number in it.
	words, _, _ := strings.Cut(core.GetAPMessageCommonFieldAsString(m, "TranslatedText"), "Text:\n")
	for _, r := range []struct {
		words       string
		least, most float64
	}{
		{`(?m)^Altitude: (-?[\d.]+) feet`, -2000, 60000},
		{`(?m)^Outside Air Temperature \(C\): (-?[\d.]+) degrees`, -90, 60},
		{`\b(\d\d):\d\d:\d\d\b`, 0, 23},
		{`\b\d\d:(\d\d):\d\d\b`, 0, 59},
		{`\b\d\d:\d\d:(\d\d)\b`, 0, 59},
	} {
		for _, found := range regexp.MustCompile(r.words).FindAllStringSubmatch(words, -1) {
			between(strconv.Quote(found[0]), found[1], r.least, r.most)
		}
	}
	return out
}

// A number that cannot be is in neither the fields nor the words.
func TestNoNumberIsImpossible(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	nines := func(number string) []string { return []string{regexp.MustCompile(`\d`).ReplaceAllString(number, "9")} }
	n := 0
	changedNumbers(nines, func(label, was, text string) {
		n++
		if bad := impossible(said(label, text)); len(bad) > 0 {
			t.Errorf("label %s %q (was %q): %q", label, text, was, bad)
		}
	})
	if n < 500 {
		t.Errorf("only %d messages were tried", n)
	}
}

// valueLines are the lines of the words that say what the fields do too.
var valueLines = regexp.MustCompile(`(?m)^(Altitude|Outside Air Temperature \(C\)|Arrival|Estimated Time of Arrival): .*$`)

// A number that is left blank, or starred out, takes its field away. It never
// becomes another value, such as a midnight or 0 feet. The one exception is half a
// position: with one of the two blank, it cannot be told from a real one on the
// equator or at Greenwich.
func TestABlankNeverBecomesAValue(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	blank := func(number string) (out []string) {
		for _, with := range []string{" ", "*", "-"} {
			out = append(out, strings.Repeat(with, len(number)))
		}
		return append(out, "")
	}
	changedNumbers(blank, func(label, was, text string) {
		before, after := said(label, was), said(label, text)
		fields, now := decodedFields(before), decodedFields(after)
		halfAPosition := now["DecodedLatitude"] == "0" || now["DecodedLongitude"] == "0"
		for name, value := range now {
			if (name == "DecodedLatitude" || name == "DecodedLongitude") && halfAPosition {
				continue
			}
			if fields[name] != value {
				t.Errorf("label %s %q (was %q): %s = %s, was %q", label, text, was, name, value, fields[name])
			}
		}
		for _, line := range valueLines.FindAllString(core.GetAPMessageCommonFieldAsString(after, "TranslatedText"), -1) {
			if !strings.Contains(core.GetAPMessageCommonFieldAsString(before, "TranslatedText"), line) {
				t.Errorf("label %s %q (was %q): says %q", label, text, was, line)
			}
		}
	})
}

// FuzzDecodedNumbers holds both decoders to the rule of TestNoNumberIsImpossible.
func FuzzDecodedNumbers(f *testing.F) {
	for _, c := range airframesMessages {
		f.Add(c[0], c[1])
	}
	for _, c := range formTests {
		f.Add(c.label, c.text)
	}
	testutil.UseConfig(f, config.Config{})
	f.Fuzz(func(t *testing.T, label, text string) {
		if bad := impossible(said(label, text)); len(bad) > 0 {
			t.Errorf("label %s %q: %q", label, text, bad)
		}
	})
}
