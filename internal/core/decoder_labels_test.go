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
		map[string]any{"DestinationAirport": "KBBB", "DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "DepartureAirport": "KAAA"}, []string{"30.500 N, 81.750 W"}},
	{"32", "010232 KAAA KBBB8\r\n/FN 0001\r\n         27L          ",
		map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "ArrivalRunway": "27L"}, []string{"Flight: 0001", "Destination Runway: 27L"}},
	{"39", "010239 KAAA KBBB7\r\n/FN 0001\r\n2250          \r\n/TCI     ", map[string]any{"DestinationAirport": "KBBB", "ETA": "2250", "DepartureAirport": "KAAA"}, []string{"Estimated Time of Arrival: 22:50 UTC"}},
	{"39", "010239 KAAA KBBB7\r\n2250N         \r\n/TCI [  ]", map[string]any{"DestinationAirport": "KBBB", "ETA": "2250", "DepartureAirport": "KAAA"}, []string{"Estimated Time of Arrival"}},
	{"30", "010230 KAAA KBBB7\r\n/FN 0001\r\nA      \r\nMADE UP WORDS\r\nAND MORE", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Text:\nMADE UP WORDS\nAND MORE"}},
	{"4G", "01024G KAAA KBBB7\r\nABCD\r\nMADE UP WORDS\r\n\r\n", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Text:\nMADE UP WORDS"}},
	{"24", "010224 KAAA KBBB7\r\n/FN 0001", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "ReportType": "Flight Information"}, []string{"Flight: 0001"}},
	{"24", "010224 KAAA KBBB7\r\nPLEASE CALL ABOUT THE GATE CHANGE", map[string]any{"DestinationAirport": "KBBB", "DepartureAirport": "KAAA"}, []string{"Text:\nPLEASE CALL ABOUT THE GATE CHANGE"}},
	{"24", "010224  AAA  BBB7\r\nCCC DDD", map[string]any{"DepartureAirport": "AAA", "DestinationAirport": "BBB"}, []string{"Origin: AAA"}},

	{"32", "33,I,,2,AAA,177671,-572389,1018,-69,35,28042,-48,700,20,35,430,440,3957,1234AB",
		map[string]any{"DepartureAirport": nil, "OutsideAirTemperatureC": -48.0, "WindDirectionDegrees": 280.0, "WindSpeedKnots": 42.0, "DecodedLatitude": 30.4992485, "DecodedLongitude": -81.7429161},
		[]string{"Airport: AAA", "30.499 N, 81.743 W", "Altitude: about 35,000 feet"}},
	// None is not a temperature.
	{"32", "33,I,,2,AAA,177671,-572389,1018,-69,35,28042,-99,700", map[string]any{"OutsideAirTemperatureC": nil, "WindSpeedKnots": 42.0, "DecodedLatitude": 30.4992485, "DecodedLongitude": -81.7429161, "WindDirectionDegrees": 280.0}, []string{"Wind"}},
	{"36", "12,M,0203,1,1,KAAA,30.50,-81.75,30.48,-81.72,35,270100,-48,70.0,12345",
		map[string]any{"DepartureAirport": "KAAA", "DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "WindSpeedKnots": 100.0, "OutsideAirTemperatureC": -48.0, "WindDirectionDegrees": 270.0}, []string{"Time: 02:03 UTC"}},
	{"33", "001,F,01,01JAN26,020304,N 30.500,W 81.750,35012, 100,KAAA,KBBB,KBBB,27L/,/,,,",
		map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "ArrivalRunway": "27L", "DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "DecodedAltitudeFeet": 35012},
		[]string{"Altitude: 35012 feet"}},
	{"33", "LDR01,002,G,,020304,020304,,,,100.5,KAAA,KBBB,KBBB,09/,/,,,", map[string]any{"DestinationAirport": "KBBB", "ArrivalRunway": "09", "DepartureAirport": "KAAA"}, []string{"Landing Data Request"}},
	// It lands somewhere else, so the runway is not the destination's.
	{"33", "LDR01,002,G,,020304,020304,,,,100.5,KAAA,KBBB,KCCC,09/,/,,,", map[string]any{"DestinationAirport": "KBBB", "ArrivalRunway": nil, "DepartureAirport": "KAAA"}, []string{"Landing Airport: KCCC"}},
	{"33", "001,C,--- --.-,---- --.-,,100.5,01,KAAA,KBBB,KBBB,27/,09/,/", map[string]any{"DestinationAirport": "KBBB", "ArrivalRunway": "27", "DepartureAirport": "KAAA"}, []string{"Origin: KAAA"}},
	{"34", "001,RB,1,KAAA,KBBB,,A1B2", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Origin: KAAA"}},
	{"35", "LRW01,002,G,,KAAA,KBBB,KBBB,A1B2", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Origin: KAAA"}},
	{"35", "12,M,01,KAAA,KBBB,1,20,,300", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Origin: KAAA"}},
	{"36", "001,A,01,020304,020304,N3030.0,W08145.0,350,0100,KAAA,KBBB,KBBB,27L/,27R/,,,",
		map[string]any{"DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "DecodedAltitudeFeet": 35000, "ArrivalRunway": "27L", "DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Flight Level: 350"}},
	{"36", "12,C,01,01JAN26,020304,30.50,-81.75,35012,12345,KAAA,KBBB,KBBB,27/-,,,",
		map[string]any{"DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "DecodedAltitudeFeet": 35012, "ArrivalRunway": "27", "DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Origin: KAAA"}},
	{"4P", "285,C,,1,01/02,AAA,BBB,,A1B2", map[string]any{"DepartureAirport": "AAA", "DestinationAirport": "BBB"}, []string{"Origin: AAA"}},
	{"14", "3,,,Y,N,Y,KBBB,020300,1234,,,,,", map[string]any{"DestinationAirport": "KBBB", "ETA": "0203"}, []string{"Arrival Estimate"}},
	{"14", "3,,,Y,N,Y,KBBB,020300,12345,MADE UP WORDS,AND MORE,,", map[string]any{"ETA": "0203", "DestinationAirport": "KBBB"}, []string{"Text:\nMADE UP WORDS,AND MORE"}},
	{"1L", "ABC1234,KAAA,0203,    ,MADE UP WORDS", map[string]any{"DepartureAirport": "KAAA", "ReportType": "Delay Report"}, []string{"Flight: ABC1234", "MADE UP WORDS"}},

	{"10", "010001/ACKMSG/0001", map[string]any{"ReportType": "Message Acknowledgment"}, []string{"Message Acknowledgment"}},
	{"10", "010001/OPSCTL/DA KAAA/DS KBBB/ETA 010203", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Origin: KAAA"}},
	{"10", "010001/APSDLDTA/01/DS KBBB0001,1,,,1", map[string]any{"DestinationAirport": "KBBB"}, []string{"Landing Data"}},
	{"16", "010001/AUTPOS/LLD N303000 W0814500\r\n/ALT 12345/SAT +000\r\n/WND 270100/TAT +000/TAS 450/CRZ 1234\r\n/FOB 012345\r\n/DAT 010126/TIM 010203",
		map[string]any{"DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "WindSpeedKnots": 100.0, "OutsideAirTemperatureC": nil, "DecodedAltitudeFeet": nil, "WindDirectionDegrees": 270.0}, []string{"30.500 N, 81.750 W"}},
	{"16", "FTX01XX0001/01010203KAAAKBBB\r\nMADE UP WORDS", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Time: 02:03 UTC", "Text:\nMADE UP WORDS"}},
	{"37", "FTX01XX0001/01010203KAAAKBBB\r\n01/01/26 02:03Z 0001\r\nN30 30.0 W081 45.0\r\n--FREETEXT--\r\nMADE UP WORDS",
		map[string]any{"DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Text:\nMADE UP WORDS"}},
	{"99", "EMR06    XX1/01010203KAAAKBBB\r\nN30300W081450,12000,020304", map[string]any{"DecodedLatitude": 30.5, "DestinationAirport": "KBBB", "DepartureAirport": "KAAA", "DecodedLongitude": -81.75}, []string{"Flight: XX1"}},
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
	{"3J", "010102 01AAA BBB ", map[string]any{"DestinationAirport": "BBB", "ETA": nil, "DepartureAirport": "AAA"}, []string{"Origin: AAA"}},

	{"44", "/FB 0100/AD KBBB/N3030.0,W08145.0,INA01,KBBB,0203", map[string]any{"DestinationAirport": "KBBB", "ETA": "0203", "DecodedLatitude": 30.5, "DecodedLongitude": -81.75}, []string{"In Range Report", "Fuel On Board: 0100"}},
	{"44", " /FB 0100/AD KBBB/N 30.500,W 81.750,INA01,KBBB,0203", map[string]any{"ETA": "0203", "DecodedLongitude": -81.75, "DestinationAirport": "KBBB", "DecodedLatitude": 30.5}, []string{"In Range Report"}},
	// The estimate is for somewhere else, or there is none.
	{"44", "/FB 0100/AD KBBB/N3030.0,W08145.0,INA01,KCCC,0203", map[string]any{"DestinationAirport": "KBBB", "ETA": nil, "DecodedLatitude": 30.5, "DecodedLongitude": -81.75}, []string{"Landing Airport: KCCC"}},
	{"44", "/FB 0100/AD KBBB/N3030.0,W08145.0,INA01,KBBB,----", map[string]any{"DestinationAirport": "KBBB", "ETA": nil, "DecodedLatitude": 30.5, "DecodedLongitude": -81.75}, []string{"Position Report\nDestination: KBBB"}},
	{"43", "/FB 0100/AD KBBB/N3030.0,W08145.0,TWX03,1,KBBB,SIGMET", map[string]any{"DestinationAirport": "KBBB", "DecodedLatitude": 30.5, "DecodedLongitude": -81.75}, []string{"Airport: KBBB\nAircraft"}},
	{"41", "/FB 0100/AD KBBB/N3030.0,W08145.0,SOM03,MADE UP WORDS,,,,", map[string]any{"DestinationAirport": "KBBB", "DecodedLatitude": 30.5, "DecodedLongitude": -81.75}, []string{"Text:\nMADE UP WORDS"}},
	{"41", " /FB 0100/AD KBBB/N 30.500,W 81.750,ABC123,SOM03,MADE UP WORDS,,,,", map[string]any{"DecodedLatitude": 30.5, "DestinationAirport": "KBBB", "DecodedLongitude": -81.75}, []string{"Flight: ABC123", "Text:\nMADE UP WORDS"}},
	{"43", "/FB 0100/AD KBBB/N3030.0,W08145.0,ABC123,ATI03,KBBB,,,", map[string]any{"DestinationAirport": "KBBB", "DecodedLatitude": 30.5, "DecodedLongitude": -81.75}, []string{"ATIS Request", "Airport: KBBB"}},
	{"43", " /FB 0100/AD KBBB/N 30.500,W 81.750,ABC123,ATI03,KBBB,KCCC,,", map[string]any{"DestinationAirport": "KBBB", "DecodedLatitude": 30.5, "DecodedLongitude": -81.75}, []string{"Airport: KBBB, KCCC"}},
	{"43", "/FB 0100/AD KBBB/N3030.0,W08145.0,ABC123,TWX03,1,KBBB,,,", map[string]any{"DestinationAirport": "KBBB", "DecodedLatitude": 30.5, "DecodedLongitude": -81.75}, []string{"Weather Request"}},
	{"43", " /FB 0100/AD KBBB/N 30.500,W 81.750,ABC123,TWX03,1,KBBB,,,", map[string]any{"DestinationAirport": "KBBB", "DecodedLatitude": 30.5, "DecodedLongitude": -81.75}, []string{"Weather Request"}},
	{"42", "/FB 0100/AD KBBB/N3030.0,W08145.0,ACK,1", map[string]any{"DecodedLatitude": 30.5, "DestinationAirport": "KBBB", "DecodedLongitude": -81.75}, []string{"Position Report"}},
	{"42", " /FB 0100/AD KBBB/N 30.500,W 81.750,ABC123,WTA03,X", map[string]any{"DecodedLatitude": 30.5, "DestinationAirport": "KBBB", "DecodedLongitude": -81.75}, []string{"Position Report"}},

	{"QA", "AAA020301000100", map[string]any{"DepartureAirport": "AAA", "GateOutTime": "0203"}, []string{"Gate Departure", "Out of the Gate: 02:03 UTC"}},
	{"QG", "---01020203", map[string]any{"DepartureAirport": nil, "GateOutTime": "0102", "GateInTime": "0203"}, []string{"In to the Gate: 02:03 UTC"}},
	{"QT", "KAAA----01020203  10", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": nil, "GateInTime": "0203", "GateOutTime": "0102"}, []string{"Return to Gate"}},
	{"QT", "KAAAKBBB01020203  10", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": nil, "GateOutTime": "0102", "GateInTime": "0203"}, []string{"Return to Gate"}},
	{"1A", "EW0001,0102,KAAA,M", map[string]any{"DepartureAirport": "KAAA", "GateOutTime": "0102"}, []string{"Flight: EW0001"}},
	{"1B", "00010203040EW0001,0102,0112,KAAA,0203,KBBB,F,1", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "GateOutTime": "0102", "WheelsOffTime": "0112", "ETA": "0203"}, []string{"Off the Runway: 01:12 UTC"}},
	{"1D", "EW0001,0203,0212,KBBB,P,", map[string]any{"DestinationAirport": "KBBB", "WheelsOnTime": "0203", "GateInTime": "0212"}, []string{"On the Runway: 02:03 UTC"}},
	{"1P", "020304,N 30.500,E  8.250,35012,270,123.456,0100,1.0T,MS80,", map[string]any{"DecodedLatitude": 30.5, "DecodedLongitude": 8.25, "DecodedAltitudeFeet": 35012}, []string{"Time: 02:03 UTC"}},
	{"18", "N 30.500,E  8.250,35012,100.5,450.1", map[string]any{"DecodedLatitude": 30.5, "DecodedAltitudeFeet": 35012, "DecodedLongitude": 8.25}, []string{"Position Report"}},
	{"18", "M01AXX0001POX,XX0001,01JAN26,020304,KAAA,KBBB,-30.500, 108.250,35012, 12345,", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "DecodedLatitude": -30.5, "DecodedLongitude": 108.25, "DecodedAltitudeFeet": 35012}, []string{"Flight: XX0001"}},
	{"11", "POS\r\nCAS 250,LAT N 30.500,LON E108.250,ALT 35012,FOB 12345,UTC 020304,PD", map[string]any{"DecodedLatitude": 30.5, "DecodedLongitude": 108.25, "DecodedAltitudeFeet": 35012}, []string{"Fuel On Board: 12345", "Time: 02:03 UTC"}},
	{"19", "DEP KAAA,DES KBBB,ETA 0203,FOB    12,DM 0100,UTC 010203", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "ETA": "0203"}, []string{"Arrival Estimate"}},
	{"20", "RST01A01010203XXX001  KAAAKBBB", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Origin: KAAA"}},
	{"23", "BRAKE/BRAKE SET  0203", map[string]any{"ReportType": "Brakes"}, []string{"Time: 02:03 UTC"}},
	// The time is when it lands, not when it starts down.
	{"2H", "TOC01,XXX001,KAAA,KBBB,01JAN26,0203,KBBB27L,100,", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "ETA": "0203"}, []string{"Top of Climb"}},
	{"2D", "TOD01,XXX001 ,KAAA,KBBB,01JAN26,0203,KBBB27L,10,", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "ETA": "0203"}, []string{"Top of Descent"}},
	{"26", "VER/077\r\nSCH/XX0001/KAAA/KBBB/01JAN\r\nETA/0203", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "ETA": "0203"}, []string{"Flight: XX0001"}},
	{"2D", "\r\nXXX001/01JAN26/X-ABCD/KAAA/KBBB/0203", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Flight: XXX001"}},
	{"4Z", "010203 01AAA BBB R00001", map[string]any{"DepartureAirport": "AAA", "DestinationAirport": "BBB"}, []string{"Time: 02:03 UTC"}},
	{"3U", "A010203 01AAA BBB 00XX  001  XX  MADE UP WARNING\r\nPLEASE MAKE UP SOME WORDS FOR THIS TEST", map[string]any{"DepartureAirport": "AAA", "DestinationAirport": "BBB"}, []string{"PLEASE MAKE UP"}},
	{"3U", "WXR01-SA,XXX001,KAAA,KBBB,01JAN26\r\nKAAA KBBB", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Weather Request", "Text:\nKAAA KBBB"}},
	{"2C", "ABC01,XXX001,KAAA,KBBB,01JAN26,1,2", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Flight: XXX001"}},
	{"2U", "VER/010/A000/M\r\nSCH/XX0001/KAAA/KBBB/01JAN/0203\r\nETA/0203\r\nPLEASE MAKE UP SOME WORDS FOR THIS TEST", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "ETA": "0203"}, []string{"Flight: XX0001", "PLEASE MAKE UP"}},
	{"3H", "MADE UP\r\nFLT XX01 - 01012026\r\nORG - KAAA DEST - KBBB\r\n", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Flight Report", "MADE UP\nFLT XX01"}},
	{"86", "V01CA001/POSWX/N303000W0814500/350/0.80/0101\r\n0203/-10  20/-56/100/2000/\r\nPLEASE MAKE UP SOME WORDS FOR THIS TEST", map[string]any{"DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "OutsideAirTemperatureC": -56.0, "ETA": nil, "DecodedAltitudeFeet": 35000}, []string{"Time: 02:03 UTC", "Flight Level: 350", "PLEASE MAKE UP"}},
	{"A1", "/XXXXXXX.CLX 0203 260101 KAAA CLRNCE 001\r\nXXX001 CLRD TO KBBB VIA AAAAA\r\nMADE UP WORDS", map[string]any{"DepartureAirport": nil, "DestinationAirport": "KBBB"}, []string{"Oceanic Clearance", "Flight: XXX001"}},
	{"3V", "ABC01,XXX001,KAAA,KBBB,01JAN26\r\nMADE UP WORDS", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Text:\nMADE UP WORDS"}},
	{"3I", "010203 01AAA BBB 01020304", map[string]any{"DepartureAirport": "AAA", "DestinationAirport": "BBB"}, []string{"Time: 02:03 UTC"}},
	{"3N", "PDC XX0001/01 AAA-BBB\r\n----ATC CLEARANCE----\r\nCLEARED AS FILED", map[string]any{"DepartureAirport": "AAA", "DestinationAirport": "BBB"}, []string{"Departure Clearance", "CLEARED AS FILED"}},
	{"5U", "OS KAAA /WXKBBB", map[string]any{"DestinationAirport": nil}, []string{"Weather Request", "Airport: KBBB"}},
	{"82", "V01CA001/LSCONF/XX0001/KAAA/KBBB/12345/--/", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Load Sheet Confirmation"}},
	{"H1", "70001,0001,B737-700,260101,XX0001,KAAA,KBBB,0123,SW0001\r\n02.03.04,CR,1000,35012,250.1,.780,-50.5,-23.1,N3030.0,W08145.0,120000", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "DecodedLatitude": 30.5, "DecodedLongitude": -81.75, "DecodedAltitudeFeet": 35012, "OutsideAirTemperatureC": -50.5}, []string{"Time: 02:03 UTC"}},
	{"H2", "02A010203KAAAKBBBN30300W081450010150  10P150      N30300W0814501234M123270014G    ", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "DecodedLatitude": nil}, []string{"Observation: 30.500 N, 81.750 W, 12340 feet, -12.3 C, wind 270 degrees at 14 knots"}},
	{"H2", "  N30300W081450123P005270000G  N30300W081450123P005399000G", map[string]any{"ReportType": "Weather Observation"}, []string{"1230 feet, 0.5 C, wind 270 degrees at 0 knots"}},
	{"26", "ETA01XXX0001 /01010102KAAAKBBB\r\nFUEL   12\r\nTEMP- 50\r\nWDIR27001\r\nWSPD  10\r\nLATN 30.500\r\nLONE  8.250\r\nETA0203", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "ETA": "0203", "OutsideAirTemperatureC": -50.0, "DecodedLongitude": 8.25, "DecodedLatitude": 30.5}, []string{"Fuel On Board: 12"}},

	// On any label.
	{"27", "/12 APU SHUTDOWN AL/ KAAA KBBB 01 020304 123B", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Report: APU SHUTDOWN AL", "Time: 02:03 UTC"}},
	{"25", "DA KAAA/DS KBBB\r\nPLEASE CALL MAINTENANCE ON ARRIVAL", map[string]any{"DestinationAirport": "KBBB", "DepartureAirport": "KAAA"}, []string{"Text:\nPLEASE CALL MAINTENANCE ON ARRIVAL"}},
	{"19", "DA KAAA/DS KBBB/FB 12.5", map[string]any{"DestinationAirport": "KBBB", "DepartureAirport": "KAAA"}, []string{"Destination: KBBB"}},
	{"26", "ETA01XXX0001 /01010102KAAAKBBB\r\nFUEL   12\r\nLATN **.***", map[string]any{"DestinationAirport": "KBBB", "DepartureAirport": "KAAA"}, []string{"Destination: KBBB"}},
	{"25", "SNS01X00001/01010203KAAAKBBBX12345", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Time: 02:03 UTC"}},
	{"2N", "XX0001/01010203KAAAKBBB\r\n01020203", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Flight: XX0001"}},
	{"1G", "KAAA,KBBB,01JAN26,42;0100;,;    ;,0120,XX0001", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Origin: KAAA"}},
	{"1R", "/XX0001/INT01/010126/KAAA/KBBB//2AB3", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Flight: XX0001"}},
	{"27", "XXX0001 POSRPT 0001/01/01 KAAA/KBBB XX-AB1\r\n/POS N30300E008150/ALT 350/MCH 800/FOB 012345", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "DecodedLatitude": 30.5, "DecodedLongitude": 8.25, "DecodedAltitudeFeet": 35000}, []string{"Flight Level: 350"}},
	{"28", "1D01 RMPSRV 0001/01 KAAA/KBBB .XX-ABC/LAV N/CAB N", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB"}, []string{"Origin: KAAA"}},
	{"2A", "DA KAAA/DS KBBB/OFF 0112/FN XXX001/CLI ------\r\n01JAN26/UTC 011200/DL1 ,/DL2 ,\r\nOUT 0102/ETA 0203/FOB 12345", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "GateOutTime": "0102", "WheelsOffTime": "0112", "ETA": "0203"}, []string{"Takeoff"}},
	{"19", "FI XX0001/DA KAAA/DS KBBB/OF 0112/FB 0123/BF 0012/UTC 0112", map[string]any{"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "WheelsOffTime": "0112"}, []string{"Flight: XX0001", "Fuel On Board: 0123"}},
	{"3T", "KBBB 1SA METAR KBBB 010203Z\r\n 27010KT 10SM CLR", map[string]any{"ReportType": "Weather Report", "DestinationAirport": nil}, []string{"27010KT 10SM CLR"}},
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
		for name, value := range decodedFields(m) {
			if _, ok := c.fields[name]; !ok {
				t.Errorf("label %s %q: %s = %s, and the table does not say that it is right", c.label, c.text, name, value)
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
		{"QA", "AAA250301000100"},
		{"QT", "KAAA----010202035"},
		{"1P", "020304,N 30.500,E  8.250,99999,270,"},
		{"3V", "T/O PERF REQ ACCEPTED"},
		{"82", "V01CA001/LSCONF/XX0001/KAAA/KBB/12345/--/"},
		{"H2", "  N99300W181450999P999270999G"},
		{"H2", "PLEASE CALL DISPATCH NOW N30300W081450123P005270000G"},
		{"H1", "70001,0001,B737-700,260101,XX0001,KAAA,KBBB,0123,SW0001\r\n99.99.04,CR,1000,35012,250.1,.780,-50.5,-23.1,N3030.0,W08145.0,120000"},
		{"H1", "70001,0001,B737-700,260101,XX0001,KAAA,KBBB,0123,SW0001\r\n02.03.04,CR,1000,-99999,250.1,.780,-50.5,-23.1,N3030.0,W08145.0,120000"},
		{"11", "POS\r\nCAS 250,LAT N 30.500,LON E108.250,ALT 99999999999999999999,FOB 12345,UTC 020304,PD"},
		{"11", "POS\r\nCAS 250,LAT N 30.500,LON E108.250,ALT 35012,FOB 12345,UTC 02039999,PD"},
		{"25", "ABC01XX0001/01010203KAAAKBBBB"},
		{"27", "XXX0001 POSRPT 0001/01/01 KAAA/KBBB XX-AB1\r\n/POS N30300E0081505"},
		{"5U", "OS KAAA /WXKATIS"},
		{"H2", "  N30600W081450123P005270000G"},
		{"24", "KAAA,KBBB,01ABC26,42"},
		// Another label's header, and none of the airports.
		{"24", "010232 KAAA KBBB8\r\n/FN 0001"},
		{"24", "010224 ---- ----8\r\n/FN 0001"},
		// Blank positions.
		{"32", "33,I,,2,AAA,0,0,1018,-69,35,28042,-48,700"},
		// 99,000 feet.
		{"32", "33,I,,2,AAA,177671,-572389,1018,-69,99,28042,-48,700"},
		{"16", "010001/AUTPOS/LLD ******* W0814500\r\n/ALT 12345/SAT ****"},
	} {
		if m, ok := core.OwnFields(c[0], c[1]); ok {
			t.Errorf("label %s %q was decoded: %v", c[0], c[1], m)
		}
	}
	for _, c := range [][2]string{{"26", "ETA01XXX0001 /01010102KAAAKBBB\r\nFUEL   12\r\nLATN **.***"}, {"19", "DA KAAA/DS KBBB/FB 12.5"}} {
		if m, _ := core.OwnFields(c[0], c[1]); strings.Contains(core.GetAPMessageCommonFieldAsString(m, "TranslatedText"), "Time") || strings.Contains(core.GetAPMessageCommonFieldAsString(m, "TranslatedText"), "Fuel") {
			t.Errorf("label %s %q: %v", c[0], c[1], m)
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
		if bad := impossible(m); len(bad) > 0 {
			t.Errorf("label %s %q: %q", label, text, bad)
		}
	})
}
