package core_test

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/decoder"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// said is the fields that one message's content gives.
func said(label, text string) core.APMessage {
	m := core.APMessage{}
	core.AddDecoding(m, core.Translate(label, text, core.FromAircraft, ""))
	return m
}

// Labels 20, 4A and 80 give degrees, minutes and tenths of a minute, which the
// Airframes decoder reads as thousandths of a degree.
func TestPositionInMinutes(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for name, c := range map[string]struct {
		label, text         string
		latitude, longitude float64
		words               string
	}{
		"label 20":     {"20", "POSN30300W081450,AAAAA,010203,330,BBBBB", 30.5, -81.75, "30.500 N, 81.750 W"},
		"with a space": {"20", "POSN30300W 81450,AAAAA,010203,330,BBBBB", 30.5, -81.75, "30.500 N, 81.750 W"},
		// Read by the same part, behind a message number and flight, behind the mark
		// of a ground system, and behind both.
		"label 20 with a flight": {"20", "M01AXX0001POSN30300W081450,AAAAA,010203,330,BBBBB", 30.5, -81.75, "30.500 N, 81.750 W"},
		"label 20 with a mark":   {"20", "- #MDPOSN30300W081450,AAAAA,010203,330,BBBBB", 30.5, -81.75, "30.500 N, 81.750 W"},
		"label 20 with both":     {"20", "- #MDM01AXX0001POSN30300W081450,AAAAA,010203,330,BBBBB", 30.5, -81.75, "30.500 N, 81.750 W"},
		"label 4A":               {"4A", "S30300E081450AAAAA ,010203330BBBBB ,011500,M50,250100,1234", -30.5, 81.75, "30.500 S, 81.750 E"},
		"label 80":               {"80", "3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ\r\n/POS N30300W081450/ALT +35000/FOB 123/UTC 1200", 30.5, -81.75, "30.500 N, 81.750 W"},
		"no slash":               {"80", "3N01 POS N30300W081450,,010203,350,      ,      ,M43,444,0550", 30.5, -81.75, "30.500 N, 81.750 W"},
		// The part about the destination, on its own and after a position.
		"H1 /DT":      {"H1", h1("PRG/DT,KBBB,31R,62,031854,524,N30300W081450,,1"), 30.5, -81.75, "30.500 N, 81.750 W"},
		"H1 POS /DT":  {"H1", h1("POSN30300W081450,ABCDE,010203,350,FGHIJ,010204,KLMNO,M50,27050,10/DT,KBBB,31R,62,031854,524,N30300W081450,,1"), 30.5, -81.75, "30.500 N, 81.750 W"},
		"H1 /DT, S E": {"H1", h1("PRG/DT,KBBB,31R,62,031854,524,S30300E081450,,1"), -30.5, 81.75, "30.500 S, 81.750 E"},
	} {
		m := said(c.label, c.text)
		latitude, longitude := core.GetAPMessageCommonFieldAsFloat64(m, "DecodedLatitude"), core.GetAPMessageCommonFieldAsFloat64(m, "DecodedLongitude")
		if math.Abs(latitude-c.latitude) > 1e-6 || math.Abs(longitude-c.longitude) > 1e-6 {
			t.Errorf("%s: %v %v, want %v %v", name, latitude, longitude, c.latitude, c.longitude)
		}
		if text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText"); !strings.Contains(text, "Aircraft Position: "+c.words) {
			t.Errorf("%s: %s", name, text)
		}
	}
	// 75.0 minutes are none.
	m := said("20", "POSN30750W081450,AAAAA,010203,330,BBBBB")
	if _, ok := m[core.ACARSProcessorPrefix+"DecodedLatitude"]; ok || strings.Contains(core.GetAPMessageCommonFieldAsString(m, "TranslatedText"), "Position:") {
		t.Errorf("a position with 75 minutes was taken: %v", m)
	}
	// Label 4A has another form, in decimal degrees.
	m = said("4A", "010203,0130, 100,33000,N 30.750,W 81.750")
	common(t, m, map[string]any{"DecodedLatitude": 30.75, "DecodedLongitude": -81.75, "ETA": "0130"})
}

// A gate is sent to an aircraft for the airport it is going to.
func TestUndeliveredGate(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := said("HX", "RA FMT 43 AAA B12\r\n")
	common(t, m, map[string]any{"DestinationAirport": "AAA"})
	if text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText"); !strings.Contains(text, "Destination: AAA") || strings.Contains(text, "Origin") {
		t.Error(text)
	}
}

// Label 16 AUTPOS has a number after ALT that is no altitude, which the decoder
// also gives as the flight level of the wind.
func TestAutposAltitude(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	if m := said("16", "M01AXX0001010001/AUTPOS/LLD N303000 W0814500 \r\n/ALT 031048/SAT -050\r\n/WND 270100/TAT -025/TAS 0450/CRZ 0780\r\n/FOB 012345\r\n/DAT 010126/TIM 010203"); m[core.ACARSProcessorPrefix+"DecodedAltitudeFeet"] != nil {
		t.Errorf("behind a message number and flight: %v", m)
	}
	for wind, words := range map[string]string{"270100": "Wind: 270 degrees at 100 knots", "******": ""} {
		m := said("16", "010001/AUTPOS/LLD N303000 W0814500 \r\n/ALT 112048/SAT -050\r\n/WND "+wind+"/TAT -025/TAS 0450/CRZ 0780\r\n/FOB 012345\r\n/DAT 010126/TIM 010203")
		common(t, m, map[string]any{"DecodedLatitude": 30.5, "DecodedLongitude": -81.75})
		if words != "" {
			common(t, m, map[string]any{"WindDirectionDegrees": 270.0, "WindSpeedKnots": 100.0})
		}
		text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText")
		if m[core.ACARSProcessorPrefix+"DecodedAltitudeFeet"] != nil || strings.Contains(text, "Altitude") || strings.Contains(text, "FL") {
			t.Errorf("%v\n%s", m, text)
		}
		if !strings.Contains(text, words) || strings.Contains(text, "Wind") != (words != "") {
			t.Errorf("wind %s: %s", wind, text)
		}
	}
}

// What no aircraft or air has is in neither the fields nor the words. Values
// with other names may well be so high.
func TestImpossibleValues(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := said("H1", h1("POSN30300W081450,ABCDE,010203,999,FGHIJ,010204,KLMNO,M245,27050,10/PR,1000,350,,,,20,27050,M50,180,P75,M10"))
	common(t, m, map[string]any{"DecodedLatitude": 30.5, "WindSpeedKnots": 50.0})
	text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText")
	for _, name := range []string{"DecodedAltitudeFeet", "OutsideAirTemperatureC"} {
		if v, ok := m[core.ACARSProcessorPrefix+name]; ok {
			t.Errorf("%s = %v", name, v)
		}
	}
	for words, want := range map[string]bool{"\nAltitude:": false, "Outside Air Temperature": false,
		"Cruise Altitude: 35000 feet": true, "Cruise Temperature (C): -50": true, "Assumed Temperature: 75": true} {
		if strings.Contains(text, words) != want {
			t.Errorf("%q in the words: %t\n%s", words, !want, text)
		}
	}
}

func TestSegmentChange(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := said("4A", "01CLER ABC1/010203KAAAKBBB\r\n+35000250.0- 20.0")
	common(t, m, map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"})
	text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText")
	if m[core.ACARSProcessorPrefix+"OutsideAirTemperatureC"] != nil || strings.Contains(text, "Timestamp") || !strings.Contains(text, "Total Air Temperature") {
		t.Errorf("%v\n%s", m, text)
	}
}

// A request for takeoff data names the runway to take off from.
func TestTakeoffDataRunway(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := said("5Z", "/B3 TO DATA REQ    / KAAA KBBB 01 010203 R27L/X")
	common(t, m, map[string]any{"DepartureRunway": "27L", "DepartureAirport": "KAAA"})
	if m[core.ACARSProcessorPrefix+"ArrivalRunway"] != nil {
		t.Errorf("%v", m)
	}
}

// The decoder makes midnight of a time left blank.
func TestBlankTime(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	const start = "00POS01,N30300W081450,350,KAAA,KBBB,0101,0102,"
	common(t, said("44", start+"0130,005.0"), map[string]any{"ETA": "0130"})
	common(t, said("44", start+"0000,005.0"), map[string]any{"ETA": "0000"})
	for _, blank := range []string{"", "    ", "9999", "0175"} {
		hasNoTime(t, "44", start+blank+",005.0", "ETA", "Arrival")
	}
	hasNoTime(t, "44", "00ETA01,N30300W081450,350,KAAA,KBBB,0101,010203,,005.0", "ETA", "Arrival")
	// Zeros elsewhere do not make a midnight.
	hasNoTime(t, "44", "00POS01,N30300W081450,350,KAAA,KBBB,0101,0102,,000000", "ETA", "Arrival")
	hasNoTime(t, "44", "00POS01,N30300W081450,350,KAAA,KBBB,0101,,0130,005.0", "", "Message Timestamp")
}

// The decoder makes 0 of a month, a day and a fuel left blank. A fuel of 0 that is
// written as one stays.
func TestBlankDateAndFuel(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	const start, briefing = "N30300W081450,350,KAAA,KBBB,", " /FB 1/2/N30.500,W081.750,ABC123,1,KAAA,0102,1,2,"
	for text, want := range map[string][]string{
		"00ETA01," + start + "0203,010203,0130,005.0":        {"Month of Year: 2", "Day of Month: 3", "Fuel Remaining: 5"},
		"00ETA01," + start + "0203,010203,0130,000.0":        {"Month of Year: 2", "Day of Month: 3", "Fuel Remaining: 0"},
		"00ETA01," + start + ",010203,0130,":                 nil,
		"00ETA01," + start + "    ,010203,0130,     ":        nil,
		"00ETA01," + start + "02  ,010203,0130,0":            {"Month of Year: 2", "Fuel Remaining: 0"},
		"00POS01," + start + "0203,0102,0130,005.0":          {"Month of Year: 2", "Day of Month: 3"},
		"00POS01," + start + ",0102,0130,005.0":              nil,
		"00OFF01,N30300W081450,KAAA,KBBB,,010203,0130,000.0": {"Fuel Remaining: 0"},
		"00OFF01,N30300W081450,KAAA,KBBB,0203,010203,0130, ": {"Month of Year: 2", "Day of Month: 3"},
		briefing + "0.0,3,4,27L,X,1,2,3,4,5":                 {"Fuel Remaining: 0"},
		briefing + " ,3,4,27L,X,1,2,3,4,5":                   nil,
	} {
		m := said("44", text)
		if m[core.ACARSProcessorPrefix+"Translation"] != core.TranslationDone {
			t.Errorf("%q is not read", text)
		}
		var got []string
		for line := range strings.Lines(core.GetAPMessageCommonFieldAsString(m, "TranslatedText")) {
			if strings.Contains(line, "Month") || strings.Contains(line, "Fuel") {
				got = append(got, strings.TrimSpace(line))
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q says %q, want %q", text, got, want)
		}
	}
}

// The decoder makes 0 feet of an altitude left blank, or starred out.
func TestBlankAltitude(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for name, c := range map[string]struct{ label, before, after, level string }{
		"H1, 35,000 feet":  {"H1", "POSN30300W081450,ABCDE,010203,", ",FGHIJ,010204,KLMNO,M50,27050,10", "350"},
		"H1":               {"H1", "POSN30300W081450,ABCDE,010203,", ",FGHIJ,010204,KLMNO,M50,27050,10", ""},
		"label 44":         {"44", "00POS01,N30300W081450,", ",KAAA,KBBB,0101,0102,0130,005.0", "   "},
		"label 44, stars":  {"44", "00POS01,N30300W081450,", ",KAAA,KBBB,0101,0102,0130,005.0", "***"},
		"label 44, ground": {"44", "00POS01,N30300W081450,", ",KAAA,KBBB,0101,0102,0130,005.0", "GRD"},
		"label 4A":         {"4A", "010203,0130, 100,", ",N 30.500,W 81.750", "     "},
		"label 16":         {"16", "POSA1N30500W 81750,AAAAA  ,010203,", ",BBBBB  ,011500,CCCCC  ,M50,25010,1234,5", ""},
	} {
		text := c.before + c.level + c.after
		if c.label == "H1" {
			text = h1(text)
		}
		m := said(c.label, text)
		var want any
		if c.level == "350" {
			want = 35000
		}
		common(t, m, map[string]any{"DecodedLatitude": 30.5})
		words := core.GetAPMessageCommonFieldAsString(m, "TranslatedText")
		if feet := m[core.ACARSProcessorPrefix+"DecodedAltitudeFeet"]; feet != want || strings.Contains(words, "Altitude") != (want != nil) {
			t.Errorf("%s: %v feet, and the words %s", name, feet, words)
		}
	}
}

// A message may give a value twice. Only the one that cannot be is left out.
func TestOneImpossibleValueOfTwo(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for name, c := range map[string]struct{ altitude, temperature, laterAltitude, laterTemperature string }{
		"the later altitude is blank":        {"350", "M50", "", "M50"},
		"the first altitude is blank":        {"", "M50", "350", "M50"},
		"the later temperature is too low":   {"350", "M50", "350", "M245"},
		"the first temperature is too low":   {"350", "M245", "350", "M50"},
		"the later ones are the ones to use": {"340", "M40", "350", "M50"},
	} {
		m := said("H1", h1("POSN30300W081450,ABCDE,010203,"+c.altitude+",FGHIJ,010204,KLMNO,"+c.temperature+",27050,10"+
			"/PSN30300W081450,010203,"+c.laterAltitude+",ABCDE,010204,FGHIJ,"+c.laterTemperature+",270,050"))
		common(t, m, map[string]any{"DecodedLatitude": 30.5, "DecodedAltitudeFeet": 35000, "OutsideAirTemperatureC": -50.0})
		text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText")
		if !strings.Contains(text, "\nAltitude: 35000 feet") || !strings.Contains(text, "\nOutside Air Temperature (C): -50 degrees") ||
			strings.Contains(text, " 0 feet") || strings.Contains(text, "-245") {
			t.Errorf("%s: %s", name, text)
		}
	}
	m := said("H1", h1("POSN30300W081450,ABCDE,010203,,FGHIJ,010204,KLMNO,M245,27050,10/PSN30300W081450,010203,,ABCDE,010204,FGHIJ,M245,270,050"))
	text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText")
	if strings.Contains(text, "Altitude") || strings.Contains(text, "Temperature") || m[core.ACARSProcessorPrefix+"DecodedAltitudeFeet"] != nil || m[core.ACARSProcessorPrefix+"OutsideAirTemperatureC"] != nil {
		t.Errorf("both cannot be: %v", m)
	}
}

// A flight summary gives the day of the month with each time, but no month.
func TestTimesWithADay(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := said("H1", h1("SUM/SM121030,100,121530,121035,98,121045,97,121500,20,021510,19"))
	common(t, m, map[string]any{"GateOutTime": "1035", "WheelsOffTime": "1045", "WheelsOnTime": "1500", "GateInTime": "1510"})
	text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText")
	for _, line := range []string{"Out of Gate Time: day 12, 10:35\n", "In Gate Time: day 2, 15:10\n"} {
		if !strings.Contains(text, line) {
			t.Errorf("no %q in %s", line, text)
		}
	}
	if strings.Contains(text, "YYYY") {
		t.Error(text)
	}
}

// A time that is none leaves no line without a value.
func TestNoEmptyLine(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	const gate = "QUXXXXXXX~1GATE ASSIGN\r\nXX0001/01 KAAA KBBB\r\nGATE A1\r\nEON "
	if text := core.GetAPMessageCommonFieldAsString(said("RA", gate+"0203Z"), "TranslatedText"); !strings.Contains(text, "Estimated On Time: 02:03") {
		t.Errorf("the message is not read: %s", text)
	}
	if text := core.GetAPMessageCommonFieldAsString(said("RA", gate+"1275Z"), "TranslatedText"); !strings.Contains(text, "A1") || strings.Contains(text, "On Time") {
		t.Error(text)
	}
}

// hasNoTime checks that neither the field nor the words say the time.
func hasNoTime(t *testing.T, label, text, field, words string) {
	t.Helper()
	m := said(label, text)
	if at, ok := m[core.ACARSProcessorPrefix+field]; ok {
		t.Errorf("%q: %s %v", text, field, at)
	}
	if said := core.GetAPMessageCommonFieldAsString(m, "TranslatedText"); said == "" || strings.Contains(said, words) || strings.Contains(said, "00:00:00") {
		t.Errorf("%q: %s", text, said)
	}
}

// A position the fields do not take is not in the words either.
func TestNoPosition(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for _, position := range []string{"N00000W000000", "N95300W081450"} {
		m := said("44", "00POS01,"+position+",350,KAAA,KBBB,0101,0102,0130,005.0")
		if text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText"); m[core.ACARSProcessorPrefix+"DecodedLatitude"] != nil || strings.Contains(text, "Position:") || !strings.Contains(text, "Arrival: 01:30") {
			t.Errorf("%s: %v", position, m)
		}
	}
}

// The weather in a landing data request is that at the airport.
func TestLandingWeather(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := said("10", "LDR01,001,D,XXX-0000-000,0,N 30.500,W 81.750,35000, 10.0,KAAA,KBBB,KBBB,27L/,/,/,1,0,270,10,,15,,,,0,0,00,,100.0,10.0,110.0,,,")
	text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText")
	if m[core.ACARSProcessorPrefix+"OutsideAirTemperatureC"] != nil || strings.Contains(text, "Outside") || strings.Contains(text, "\nWind") ||
		!strings.Contains(text, "Landing Airport Temperature (C): 15") || !strings.Contains(text, "Landing Airport Wind: 270") {
		t.Errorf("%v\n%s", m, text)
	}
}

func TestDecodedFacts(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	common(t, said("80", "3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ\r\n/POS N30300W081450/ALT +35000/SAT -50/SWND 100/DWND 270/ETA 0130"),
		map[string]any{"ReportType": "Airline Defined Position Report", "ETA": "0130", "OutsideAirTemperatureC": -50.0, "WindDirectionDegrees": 270.0, "WindSpeedKnots": 100.0})
	// What the receiver's decoder said stays.
	m := testutil.DecodeACARS(t, `{"label":"80","eta":"0145","text":"3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ\r\n/ETA 0130"}`).Prepare()
	common(t, m, map[string]any{"ETA": "0145"})
	// Our own decoders say what the message is too.
	common(t, said("19", "POS >AAAAA /0102/1/FL330/270100"), map[string]any{"ReportType": "Position Report"})
	// Nothing said, no fields.
	m = said("H1", "#DFB A1B2C3 004,00012,QX9")
	for _, name := range []string{"ReportType", "AlternateAirport", "ArrivalRunway", "DepartureRunway", "OutsideAirTemperatureC", "WindDirectionDegrees", "WindSpeedKnots"} {
		if v, ok := m[core.ACARSProcessorPrefix+name]; ok {
			t.Errorf("%s = %v", name, v)
		}
	}
}

func TestLabelDescription(t *testing.T) {
	for label, want := range map[string]string{
		"H2": "Weather observations from the aircraft", "37": "Airline defined, mostly position reports", "3F": "Airline defined",
		"83": "Airline defined downlink, mostly position reports", "81": "Airline defined downlink", "??": "", "": "",
	} {
		if got := core.LabelDescription(label); got != want {
			t.Errorf("%s: %q", label, got)
		}
	}
	for _, c := range [][2]string{{"group:position", "37"}, {"group:weather", "5U"}, {"group:atc", "B4"}} {
		if !core.HasLabel([]string{c[0]}, c[1]) {
			t.Errorf("%s is not in %s", c[1], c[0])
		}
	}
}

// Each correction is for something the Airframes decoder still reads wrong. A
// failure here means that a new version reads it right: remove the correction,
// or it takes away or changes a value that is good. The checksum is made by
// "<crc>".
func TestCorrectionsAreNeeded(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	needed := map[string]bool{}
	for _, c := range []struct {
		decoder, issue, label, text string
		// What it says that is wrong.
		wrong []string
	}{
		{"label-20-pos", "628", "20", "POSN30300W081450,AAAAA,010203,330,BBBBB", []string{"Aircraft Position: 30.300 N, 81.450 W"}},
		{"label-4a", "691", "4A", "S30300E081450AAAAA ,010203330BBBBB ,011500,M50,250100,1234", []string{"Aircraft Position: 30.300 S, 81.450 E"}},
		{"label-80", "627", "80", "3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ\r\n/POS N30300W081450/ALT +35000", []string{"Aircraft Position: 30.300 N, 81.450 W"}},
		{"label-80", "689", "80", "3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ\r\n/POS N30.500W081.750/ALT +35000", []string{"Aircraft Position: 0.508 N, 1.363 W"}},
		{"label-4a-01", "692", "4A", "01CLER ABC1/010203KAAAKBBB\r\n+35000250.0- 20.0", []string{"Message Timestamp: 01:02:03", "Outside Air Temperature (C): -20 degrees"}},
		{"label-16-autpos", "631", "16", "010001/AUTPOS/LLD N303000 W0814500 \r\n/ALT 112048/SAT -050\r\n/WND 270100/TAT -025/TAS 0450/CRZ 0780\r\n/FOB 012345\r\n/DAT 010126/TIM 010203", []string{"Altitude: 112048 feet", "Wind Data: POSITION at FL1120: 270° at 100kt"}},
		{"label-hx", "694", "HX", "RA FMT 43 AAA B12", []string{"Origin: AAA"}},
		{"label-5z-slash", "695", "5Z", "/B3 TO DATA REQ    / KAAA KBBB 01 010203 R27L/X", []string{"Arrival Runway: 27L"}},
		// Not faults, but not what our fields mean.
		{"arinc-702", "", "H1", "PWI/RW27L,,,,9,P0015,1000,,P15.09R,,,,9,P0015,1000,,P15:KAAA<crc>", []string{"Departure Runway: 27L"}},
		{"label-10-ldr", "", "10", "LDR01,001,D,XXX-0000-000,0,N 30.500,W 81.750,35000, 10.0,KAAA,KBBB,KBBB,27L/,/,/,1,0,270,10,,15,,,,0,0,00,,100.0,10.0,110.0,,,", []string{"Wind: 270 degrees at 10 knots", "Outside Air Temperature (C): 15 degrees"}},
	} {
		needed[c.decoder] = true
		text := c.text
		if start, ok := strings.CutSuffix(text, "<crc>"); ok {
			text = start + fmt.Sprintf("%04X", core.CRCGenibus(start))
		}
		name, lines, err := core.AirframesSays(c.label, text)
		if err != nil || name != c.decoder {
			t.Errorf("%q is read by %q (%v), not %q", text, name, err, c.decoder)
			continue
		}
		for _, wrong := range c.wrong {
			if !slices.Contains(lines, wrong) {
				t.Errorf("%s no longer says %q (issue %s): is its correction still needed? It says:\n%s", c.decoder, wrong, c.issue, strings.Join(lines, "\n"))
			}
		}
	}
	for _, name := range core.AirframesCorrected() {
		if !needed[name] {
			t.Errorf("no message here shows that the correction of %s is needed", name)
		}
	}
}

// The same for the check of times that build.mjs adds to the decoder (693).
func TestTimeCheckIsNeeded(t *testing.T) {
	check := regexp.MustCompile(`(?m)^ *if \(!/\^.*/\.test\(time\)\) return NaN;\n`)
	if n := len(check.FindAllString(decoder.Bundle, -1)); n != 2 {
		t.Fatalf("%d checks of times in the bundle, want 2", n)
	}
	original, err := core.NewAirframesDecoder(check.ReplaceAllString(decoder.Bundle, ""))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"00POS01,N30300W081450,350,KAAA,KBBB,0101,0102,,005.0", "00ETA01,N30300W081450,350,KAAA,KBBB,0101,010203,,005.0"} {
		answer, err := original.Call("44", text)
		if err != nil || !strings.Contains(answer, `"00:00:00"`) {
			t.Errorf("%q no longer has an arrival at midnight (%v): is the check in build.mjs still needed? %s", text, err, answer)
		}
	}
}

// The same for what build.mjs does about a month, a day and a fuel left blank.
func TestBlankCheckIsNeeded(t *testing.T) {
	bundle := decoder.Bundle
	for to, from := range map[string]string{
		"if (!(month > 0)) {":                         "if (isNaN(month)) {",
		"if (!(day > 0)) {":                           "if (isNaN(day)) {",
		`data[8].trim() === "" ? NaN : `:              "",
		"value) {\n      if (isNaN(value)) return;\n": "value) {\n",
	} {
		if n := strings.Count(bundle, to); n != 1 {
			t.Fatalf("%q is %d times in the bundle, want once", to, n)
		}
		bundle = strings.Replace(bundle, to, from, 1)
	}
	original, err := core.NewAirframesDecoder(bundle)
	if err != nil {
		t.Fatal(err)
	}
	for text, wrong := range map[string][]string{
		"00ETA01,N30300W081450,350,KAAA,KBBB,,010203,0130,":                     {`"Month of Year","value":"0"`, `"Day of Month","value":"0"`, `"Fuel Remaining","value":"0"`},
		" /FB 1/2/N30.500,W081.750,ABC123,1,KAAA,0102,1,2,,3,4,27L,X,1,2,3,4,5": {`"Fuel Remaining","value":"NaN"`},
	} {
		answer, err := original.Call("44", text)
		for _, w := range wrong {
			if err != nil || !strings.Contains(answer, w) {
				t.Errorf("%q no longer says %q (%v): is the check in build.mjs still needed? %s", text, w, err, answer)
			}
		}
	}
}

func TestSeveralTakeoffRunways(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for data, want := range map[string]string{"RW27L,,,,9,P0015,1000,,P15": "27L", "RW27L,,,,9,P0015,1000,,P15.09R,,,,9,P0015,1000,,P15": ""} {
		text := "PWI/" + data + ":KAAA"
		m := said("H1", text+fmt.Sprintf("%04X", core.CRCGenibus(text)))
		common(t, m, map[string]any{"DepartureAirport": "KAAA"})
		if runway := core.GetAPMessageCommonFieldAsString(m, "DepartureRunway"); runway != want {
			t.Errorf("%s: runway %q, want %q", data, runway, want)
		}
	}
}

// A report of nothing but zeros has nothing to say.
func TestZeroReport(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	const zeros = "A38/A32001,1,1/C1TRP,000000,000000,0000000,000,00000/C2000,0000000,0000000,0000,00000/C300000,00000,00000,00000,00,00,00,00/C4000,0,0000000/"
	if m := said("H1", zeros); m[core.ACARSProcessorPrefix+"Translation"] != core.TranslationNone {
		t.Errorf("%v", m)
	}
}

// An aircraft whose clock is wrong dates its messages years away. The date is not
// said then; what else the message says is.
func TestDateFarFromTheReceipt(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	// Label 16 has the date of 26 January 2001, which 980471045 is on.
	text := "010001/AUTPOS/LLD N303000 W0814500 \r\n/ALT 112048/SAT -050\r\n/WND 270100/TAT -025/TAS 0450/CRZ 0780\r\n/FOB 012345\r\n/DAT 010126/TIM 010203"
	const line = "Message Timestamp: 2001-01-26T01:02:03Z"
	for _, c := range []struct {
		received int64
		said     bool
	}{{980471045, true}, {980471045 + 360*86400, true}, {980471045 + 370*86400, false}, {980471045 - 370*86400, false}, {0, true}} {
		for kind, m := range map[string]core.APMessage{
			"ACARS": testutil.DecodeACARS(t, fmt.Sprintf(`{"timestamp":%d,"label":"16","text":%q}`, c.received, text)).Prepare(),
			"VDLM2": testutil.DecodeVDLM2(t, fmt.Sprintf(`{"vdl2":{"t":{"sec":%d},"avlc":{"acars":{"label":"16","msg_text":%q}}}}`, c.received, text)).Prepare(),
		} {
			words := core.GetAPMessageCommonFieldAsString(m, "TranslatedText")
			if strings.Contains(words, line) != c.said || !strings.Contains(words, "Wind: 270 degrees at 100 knots") {
				t.Errorf("%s received at %d: %s", kind, c.received, words)
			}
		}
	}
}
