package core_test

import (
	"math"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Every message here is made up.
var formTests = []struct {
	label, text string
	fields      map[string]any
	words       []string
}{
	{"18", "010203,N999ZZ/XX0001,N3130.00 W08115.00,112246,16041,370,271132",
		map[string]any{"DecodedLatitude": 31.5, "DecodedLongitude": -81.25, "DecodedPositionSource": "label 18"},
		[]string{"Time: 01:02 UTC", "Flight: XX0001", "31.500 N, 81.250 W"}},
	{"19", "POS >ABCDE /1819/13597/FL360/273051", map[string]any{"WindDirectionDegrees": 273.0, "WindSpeedKnots": 51.0},
		[]string{"Waypoint: ABCDE", "Time: 18:19 UTC", "Flight Level: 360", "Wind: 273 degrees at 51 knots"}},
	{"4R", "C32AA1         1OSAFL XX1097/15/16 AAA BBB 106 0230Z 270/0062/0012 1     ",
		map[string]any{"DepartureAirport": "AAA", "DestinationAirport": "BBB"}, []string{"Flight: XX1097"}},
	{"4R", "C311           2MADE UP WORDS\rAND MORE\r\r\r", map[string]any{"ReportType": "Crew Message"}, []string{"Crew Message\nText:\nMADE UP WORDS\nAND MORE"}},
	{"4R", "C318Q1A0001    1MADE UP WORDS", nil, []string{"MADE UP WORDS"}},

	{"17", "010217 KAAA KBBB7\r\n/FN 0001\r\nABCDE   02033500315-452701000001234\r\n",
		map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "ETA": "0315", "OutsideAirTemperatureC": -45.0, "WindDirectionDegrees": 270.0, "WindSpeedKnots": 100.0},
		[]string{"Waypoint: ABCDE", "Time: 02:03 UTC", "Flight Level: 350", "Flight: 0001"}},
	{"45", "010245 KAAA KBBB7\r\n/FN 0001\r\n0304      ABCDE                       N30300W081450",
		map[string]any{"DestinationAirport": "KBBB", "DecodedLatitude": 30.5, "DecodedLongitude": -81.75}, []string{"30.500 N, 81.750 W"}},
	{"32", "010232 KAAA KBBB8\r\n/FN 0001\r\n         27L          ",
		map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "ArrivalRunway": "27L"}, []string{"Flight: 0001", "Destination Runway: 27L"}},
	{"39", "010239 KAAA KBBB7\r\n/FN 0001\r\n2250          \r\n/TCI     ", map[string]any{"DestinationAirport": "KBBB", "ETA": "2250"}, []string{"Estimated Time of Arrival: 22:50 UTC"}},
	{"39", "010239 KAAA KBBB7\r\n2250N         \r\n/TCI [  ]", map[string]any{"DestinationAirport": "KBBB", "ETA": "2250"}, []string{"Estimated Time of Arrival"}},
	{"30", "010230 KAAA KBBB7\r\n/FN 0001\r\nA      \r\nMADE UP WORDS\r\nAND MORE", map[string]any{"DepartureAirport": "KAAA"}, []string{"Text:\nMADE UP WORDS\nAND MORE"}},
	{"4G", "01024G KAAA KBBB7\r\nABCD\r\nMADE UP WORDS\r\n\r\n", map[string]any{"DepartureAirport": "KAAA"}, []string{"Text:\nMADE UP WORDS"}},
	{"24", "010224 KAAA KBBB7\r\n/FN 0001", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "ReportType": "Flight Information"}, []string{"Flight: 0001"}},
	{"24", "010224 KAAA KBBB7\r\nPLEASE CALL ABOUT THE GATE CHANGE", map[string]any{"DestinationAirport": "KBBB"}, []string{"Text:\nPLEASE CALL ABOUT THE GATE CHANGE"}},
	{"24", "010224  AAA  BBB7\r\nCCC DDD", map[string]any{"DepartureAirport": "AAA", "DestinationAirport": "BBB"}, []string{"Origin: AAA"}},

	{"32", "33,I,,2,AAA,177671,-572389,1018,-69,35,28042,-48,700,20,35,430,440,3957,1234AB",
		map[string]any{"DepartureAirport": nil, "OutsideAirTemperatureC": -48.0, "WindDirectionDegrees": 280.0, "WindSpeedKnots": 42.0},
		[]string{"Airport: AAA", "30.499 N, 81.743 W", "Altitude: about 35,000 feet"}},
	// None is not a temperature.
	{"32", "33,I,,2,AAA,177671,-572389,1018,-69,35,28042,-99,700", map[string]any{"OutsideAirTemperatureC": nil, "WindSpeedKnots": 42.0}, []string{"Wind"}},
	{"36", "12,M,0203,1,1,KAAA,30.50,-81.75,30.48,-81.72,35,270100,-48,70.0,12345",
		map[string]any{"DepartureAirport": "KAAA", "DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "WindSpeedKnots": 100.0}, []string{"Time: 02:03 UTC"}},
	{"33", "001,F,01,01JAN26,020304,N 30.500,W 81.750,35012, 100,KAAA,KBBB,KBBB,27L/,/,,,",
		map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "ArrivalRunway": "27L", "DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "DecodedAltitudeFeet": 35012},
		[]string{"Altitude: 35012 feet"}},
	{"33", "LDR01,002,G,,020304,020304,,,,100.5,KAAA,KBBB,KBBB,09/,/,,,", map[string]any{"DestinationAirport": "KBBB", "ArrivalRunway": "09"}, []string{"Landing Data Request"}},
	// It lands somewhere else, so the runway is not the destination's.
	{"33", "LDR01,002,G,,020304,020304,,,,100.5,KAAA,KBBB,KCCC,09/,/,,,", map[string]any{"DestinationAirport": "KBBB", "ArrivalRunway": nil}, []string{"Landing Airport: KCCC"}},
	{"33", "001,C,--- --.-,---- --.-,,100.5,01,KAAA,KBBB,KBBB,27/,09/,/", map[string]any{"DestinationAirport": "KBBB", "ArrivalRunway": "27"}, []string{"Origin: KAAA"}},
	{"34", "001,RB,1,KAAA,KBBB,,A1B2", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Origin: KAAA"}},
	{"35", "LRW01,002,G,,KAAA,KBBB,KBBB,A1B2", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Origin: KAAA"}},
	{"35", "12,M,01,KAAA,KBBB,1,20,,300", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Origin: KAAA"}},
	{"36", "001,A,01,020304,020304,N3030.0,W08145.0,350,0100,KAAA,KBBB,KBBB,27L/,27R/,,,",
		map[string]any{"DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "DecodedAltitudeFeet": 35000, "ArrivalRunway": "27L"}, []string{"Flight Level: 350"}},
	{"36", "12,C,01,01JAN26,020304,30.50,-81.75,35012,12345,KAAA,KBBB,KBBB,27/-,,,",
		map[string]any{"DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "DecodedAltitudeFeet": 35012, "ArrivalRunway": "27"}, []string{"Origin: KAAA"}},
	{"4P", "285,C,,1,01/02,AAA,BBB,,A1B2", map[string]any{"DepartureAirport": "AAA", "DestinationAirport": "BBB"}, []string{"Origin: AAA"}},
	{"14", "3,,,Y,N,Y,KBBB,020300,1234,,,,,", map[string]any{"DestinationAirport": "KBBB", "ETA": "0203"}, []string{"Arrival Estimate"}},
	{"14", "3,,,Y,N,Y,KBBB,020300,12345,MADE UP WORDS,AND MORE,,", map[string]any{"ETA": "0203"}, []string{"Text:\nMADE UP WORDS,AND MORE"}},
	{"1L", "ABC1234,KAAA,0203,    ,MADE UP WORDS", map[string]any{"DepartureAirport": "KAAA", "ReportType": "Delay Report"}, []string{"Flight: ABC1234", "MADE UP WORDS"}},

	{"10", "010001/ACKMSG/0001", map[string]any{"ReportType": "Message Acknowledgment"}, []string{"Message Acknowledgment"}},
	{"10", "010001/OPSCTL/DA KAAA/DS KBBB/ETA 010203", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Origin: KAAA"}},
	{"10", "010001/APSDLDTA/01/DS KBBB0001,1,,,1", map[string]any{"DestinationAirport": "KBBB"}, []string{"Landing Data"}},
	{"16", "010001/AUTPOS/LLD N303000 W0814500\r\n/ALT 12345/SAT +000\r\n/WND 270100/TAT +000/TAS 450/CRZ 1234\r\n/FOB 012345\r\n/DAT 010126/TIM 010203",
		map[string]any{"DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "WindSpeedKnots": 100.0, "OutsideAirTemperatureC": nil, "DecodedAltitudeFeet": nil}, []string{"30.500 N, 81.750 W"}},
	{"16", "FTX01XX0001/01010203KAAAKBBB\r\nMADE UP WORDS", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Time: 02:03 UTC", "Text:\nMADE UP WORDS"}},
	{"37", "FTX01XX0001/01010203KAAAKBBB\r\n01/01/26 02:03Z 0001\r\nN30 30.0 W081 45.0\r\n--FREETEXT--\r\nMADE UP WORDS",
		map[string]any{"DecodedLatitude": 30.5, "DecodedLongitude": -81.75}, []string{"Text:\nMADE UP WORDS"}},
	{"99", "EMR06    XX1/01010203KAAAKBBB\r\nN30300W081450,12000,020304", map[string]any{"DecodedLatitude": 30.5, "DestinationAirport": "KBBB"}, []string{"Flight: XX1"}},
	{"20", "   0101234KAAAKBBB  123456789012345678", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Origin: KAAA"}},
	{"4s", "CFWTL/001/BBB/27R/L/   /  /", map[string]any{"DestinationAirport": "BBB", "ArrivalRunway": "27R"}, []string{"Flight: 001"}},
	// The airport of an ATIS or weather request is only one that is asked about.
	{"5D", "KBBBA123", map[string]any{"DestinationAirport": nil}, []string{"ATIS Request", "Airport: KBBB"}},
	{"5U", "001WX01020304N3030.0W08145.01234567890\r\n002AQ,KAAA,KBBB,,,", map[string]any{"DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "DestinationAirport": nil}, []string{"Time: 02:03 UTC", "Airport: KAAA, KBBB"}},
	{"5Z", "05KBBB REQUEST GATE ASSIGNMENT ETA0203", map[string]any{"DestinationAirport": "KBBB", "ETA": "0203"}, []string{"Gate Request"}},
	{"5Z", "/71 MADE UP       / KAAA KBBB 01 020304 1", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Time: 02:03 UTC"}},

	{"Q2", "   0203 100/DS KBBB", map[string]any{"DestinationAirport": "KBBB", "ETA": "0203"}, []string{"Arrival Estimate"}},
	{"Q3", "0202 0203", map[string]any{"ReportType": "Clock Update"}, []string{"Time: 02:03 UTC"}},
	{"Q7", "OS KBBB /EON0203", map[string]any{"ETA": "0203", "DestinationAirport": nil}, []string{"Airport: KBBB"}},
	{"3F", "010102 01AAA BBB 0203N", map[string]any{"DepartureAirport": "AAA", "DestinationAirport": "BBB", "ETA": "0203"}, []string{"Time: 01:02 UTC"}},
	{"3J", "010102 01AAA BBB ", map[string]any{"DestinationAirport": "BBB", "ETA": nil}, []string{"Origin: AAA"}},

	{"44", "/FB 0100/AD KBBB/N3030.0,W08145.0,INA01,KBBB,0203", map[string]any{"DestinationAirport": "KBBB", "ETA": "0203", "DecodedLatitude": 30.5}, []string{"In Range Report", "Fuel On Board: 0100"}},
	{"44", " /FB 0100/AD KBBB/N 30.500,W 81.750,INA01,KBBB,0203", map[string]any{"ETA": "0203", "DecodedLongitude": -81.75}, []string{"In Range Report"}},
	// The estimate is for somewhere else, or there is none.
	{"44", "/FB 0100/AD KBBB/N3030.0,W08145.0,INA01,KCCC,0203", map[string]any{"DestinationAirport": "KBBB", "ETA": nil}, []string{"Landing Airport: KCCC"}},
	{"44", "/FB 0100/AD KBBB/N3030.0,W08145.0,INA01,KBBB,----", map[string]any{"DestinationAirport": "KBBB", "ETA": nil}, []string{"Position Report\nDestination: KBBB"}},
	{"43", "/FB 0100/AD KBBB/N3030.0,W08145.0,TWX03,1,KBBB,SIGMET", map[string]any{"DestinationAirport": "KBBB"}, []string{"Airport: KBBB\nAircraft"}},
	{"41", "/FB 0100/AD KBBB/N3030.0,W08145.0,SOM03,MADE UP WORDS,,,,", map[string]any{"DestinationAirport": "KBBB"}, []string{"Text:\nMADE UP WORDS"}},
	{"41", " /FB 0100/AD KBBB/N 30.500,W 81.750,ABC123,SOM03,MADE UP WORDS,,,,", map[string]any{"DecodedLatitude": 30.5}, []string{"Flight: ABC123", "Text:\nMADE UP WORDS"}},
	{"43", "/FB 0100/AD KBBB/N3030.0,W08145.0,ABC123,ATI03,KBBB,,,", map[string]any{"DestinationAirport": "KBBB"}, []string{"ATIS Request", "Airport: KBBB"}},
	{"43", " /FB 0100/AD KBBB/N 30.500,W 81.750,ABC123,ATI03,KBBB,KCCC,,", map[string]any{"DestinationAirport": "KBBB"}, []string{"Airport: KBBB, KCCC"}},
	{"43", "/FB 0100/AD KBBB/N3030.0,W08145.0,ABC123,TWX03,1,KBBB,,,", map[string]any{"DestinationAirport": "KBBB"}, []string{"Weather Request"}},
	{"43", " /FB 0100/AD KBBB/N 30.500,W 81.750,ABC123,TWX03,1,KBBB,,,", map[string]any{"DestinationAirport": "KBBB"}, []string{"Weather Request"}},
	{"42", "/FB 0100/AD KBBB/N3030.0,W08145.0,ACK,1", map[string]any{"DecodedLatitude": 30.5}, []string{"Position Report"}},
	{"42", " /FB 0100/AD KBBB/N 30.500,W 81.750,ABC123,WTA03,X", map[string]any{"DecodedLatitude": 30.5}, []string{"Position Report"}},
}

// Every form has a message here, whose fields and words are right.
func TestLabelForms(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	tested := map[int]bool{}
	for _, c := range formTests {
		tested[core.FormFor(c.label, c.text)] = true
		m := core.APMessage{}
		core.AddDecoding(m, core.Translate(c.label, c.text, core.FromAircraft, ""))
		text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText")
		for _, want := range c.words {
			if !strings.Contains(text, want) {
				t.Errorf("label %s %q lacks %q:\n%s", c.label, c.text, want, text)
			}
		}
		for name, want := range c.fields {
			got := m[core.ACARSProcessorPrefix+name]
			if a, ok := got.(float64); ok {
				if b, ok := want.(float64); ok && math.Abs(a-b) < 1e-6 {
					continue
				}
			}
			if got != want {
				t.Errorf("label %s %q: %s = %v, want %v", c.label, c.text, name, got, want)
			}
		}
	}
	for i := range core.Forms() {
		if !tested[i] {
			t.Errorf("no message for form %d", i)
		}
	}
}

// What only looks like a form gives nothing rather than something wrong.
func TestNotLabelForms(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for _, c := range [][2]string{
		// Times, minutes and directions there are none of.
		{"18", "250203,N999ZZ/XX0001,N3130.00 W08115.00,1,2,3,4"},
		{"18", "010203,N999ZZ/XX0001,N3160.00 W08115.00,1,2,3,4"},
		{"18", "010203,N999ZZ/XX0001,N9930.00 W08115.00,1,2,3,4"},
		{"18", "(2/ABC"},
		{"19", "POS ABCDE /2519/13597/FL360/273051"},
		{"19", "POS ABCDE /1819/13597/FL360/399051"},
		{"19", "POS ABCDE /1819/13597/FL360/999051"},
		{"19", "POS ABCDE /1819/13597/FL360/27305"},
		{"19", "POS ABCDE /1819/13597/FL999/273051"},
		{"19", "ETA\r\nDEP KAAA"},
		{"4R", "C311           2\r\r"},
		{"4R", "C99 SOMETHING"},
		{"14", "3,,,Y,N,Y,KBBB,996300,1234,,,,,"},
		{"5D", "MESSAGES"},
		{"5Z", "05KBBB REQUEST GATE ASSIGNMENT ETA050203"},
		{"Q2", "   0203 100/DS KBBBX"},
		{"Q7", "OS KBBB /EON050203"},
		{"33", "001,F,01,01JAN26,020304,N 30.500,W 81.750,99999, 100,KAAA,KBBB,KBBB,27L/"},
		{"Q2", "   2463 100/DS KBBB"},
		{"33", "001,F,01,01JAN26,020304,N 99.500,W 81.750,35012, 100,KAAA,KBBB,KBBB,27L/"},
		{"44", "/FB 0100/AD KBBB/N3060.0,W08145.0,INA01,KBBB,0203"},
		// Another label's header, and none of the airports.
		{"24", "010232 KAAA KBBB8\r\n/FN 0001"},
		{"24", "010224 ---- ----8\r\n/FN 0001"},
		// Blank positions.
		{"32", "33,I,,2,AAA,0,0,1018,-69,35,28042,-48,700"},
		{"16", "010001/AUTPOS/LLD ******* W0814500\r\n/ALT 12345/SAT ****"},
	} {
		if m, ok := core.OwnFields(c[0], c[1]); ok {
			t.Errorf("label %s %q was decoded: %v", c[0], c[1], m)
		}
	}
	// A line after the header that is no runway or time leaves the header.
	for _, c := range [][2]string{{"32", "010232 KAAA KBBB8\r\n/FN 0001\r\n  63  "}, {"32", "010232 KAAA KBBB8\r\n/FN 0001\r\n  27   30  "}, {"39", "010239 KAAA KBBB7\r\n9999 "}} {
		m, ok := core.OwnFields(c[0], c[1])
		if !ok || m[core.ACARSProcessorPrefix+"ArrivalRunway"] != nil || m[core.ACARSProcessorPrefix+"ETA"] != nil || m[core.ACARSProcessorPrefix+"DestinationAirport"] != "KBBB" {
			t.Errorf("label %s %q: %v", c[0], c[1], m)
		}
	}
}

// go test -fuzz FuzzLabelForms -fuzztime 1m ./internal/core
func FuzzLabelForms(f *testing.F) {
	for _, c := range formTests {
		f.Add(c.label, c.text)
	}
	f.Fuzz(func(t *testing.T, label, text string) {
		m, ok := core.OwnFields(label, text)
		if !ok {
			return
		}
		if latitude, ok := m[core.ACARSProcessorPrefix+"DecodedLatitude"].(float64); ok && !(math.Abs(latitude) <= 90) {
			t.Errorf("latitude %v", latitude)
		}
		if longitude, ok := m[core.ACARSProcessorPrefix+"DecodedLongitude"].(float64); ok && !(math.Abs(longitude) <= 180) {
			t.Errorf("longitude %v", longitude)
		}
	})
}
