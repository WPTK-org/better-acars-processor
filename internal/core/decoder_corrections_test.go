package core_test

import (
	"math"
	"strings"
	"testing"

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
		"label 4A":     {"4A", "S30300E081450AAAAA ,010203330BBBBB ,011500,M50,250100,1234", -30.5, 81.75, "30.500 S, 81.750 E"},
		"label 80":     {"80", "3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ\r\n/POS N30300W081450/ALT +35000/FOB 123/UTC 1200", 30.5, -81.75, "30.500 N, 81.750 W"},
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

// Label 16 AUTPOS has a number after ALT that is no altitude.
func TestAutposAltitude(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := said("16", "010001/AUTPOS/LLD N303000 W0814500 \r\n/ALT 112048/SAT -050\r\n/WND 270100/TAT -025/TAS 0450/CRZ 0780\r\n/FOB 012345\r\n/DAT 010126/TIM 010203")
	common(t, m, map[string]any{"DecodedLatitude": 30.5, "DecodedLongitude": -81.75})
	if text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText"); m[core.ACARSProcessorPrefix+"DecodedAltitudeFeet"] != nil || strings.Contains(text, "Altitude") {
		t.Errorf("%v\n%s", m, text)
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
	for _, blank := range []string{"", "9999"} {
		if eta, ok := said("44", start+blank+",005.0")[core.ACARSProcessorPrefix+"ETA"]; ok {
			t.Errorf("%q: ETA %v", blank, eta)
		}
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
