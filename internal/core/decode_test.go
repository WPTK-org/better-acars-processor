package core_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestTranslateAirframes(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := testutil.DecodeACARS(t, `{"label":"80","text":"3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ\r\n/POS N40123W075456/ALT +35000/FOB 123/UTC 1200"}`).Prepare()
	common(t, m, map[string]any{"Translation": core.TranslationDone, "DepartureAirport": "KAAA", "DestinationAirport": "KBBB"})
	text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText")
	for _, want := range []string{"Position Report", "Altitude: 35000 feet", "Fuel On Board: 123"} {
		if !strings.Contains(text, want) {
			t.Errorf("TranslatedText lacks %q:\n%s", want, text)
		}
	}
	vdlm2 := testutil.DecodeVDLM2(t, `{"vdl2":{"avlc":{"acars":{"label":"QQ","msg_text":"KAAAKBBB1200"}}}}`).Prepare()
	common(t, vdlm2, map[string]any{"Translation": core.TranslationDone, "DepartureAirport": "KAAA", "DestinationAirport": "KBBB"})
}

// What the receiver's decoder said stays.
func TestTranslationKeepsFeedAirports(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := testutil.DecodeACARS(t, `{"label":"QQ","depa":"KCCC","text":"KAAAKBBB1200"}`).Prepare()
	common(t, m, map[string]any{"DepartureAirport": "KCCC", "DestinationAirport": "KBBB"})
}

func TestUntranslated(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for _, data := range []string{`{}`, `{"label":"H1","text":"#DFB A1B2C3 004,00012,QX9"}`} {
		common(t, testutil.DecodeACARS(t, data).Prepare(), map[string]any{"Translation": core.TranslationNone, "TranslatedText": ""})
	}
}

// The decoders see the line endings; MessageText does not have them.
func TestOriginalTextKept(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := testutil.DecodeACARS(t, `{"text":"one\r\ntwo"}`)
	if m.MessageText != "one\ntwo" || m.OriginalText != "one\r\ntwo" {
		t.Errorf("%q %q", m.MessageText, m.OriginalText)
	}
	if plain := testutil.DecodeACARS(t, `{"text":"one"}`); plain.OriginalText != "" {
		t.Errorf("OriginalText %q for text that did not change", plain.OriginalText)
	}
}

func TestPlainLanguage(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for text, want := range map[string]string{
		"SMOOTH RIDE UP HERE":  core.TranslationPlain,
		"Y,N,Y,KAAA,000000,Q1": core.TranslationNone,
	} {
		m := testutil.DecodeACARS(t, `{"label":"81","text":"`+text+`"}`).Prepare()
		common(t, m, map[string]any{"Translation": want})
	}
	m := testutil.DecodeACARS(t, `{"label":"H1","text":"OIL PRESSURE VALIDATED FOR ENGINE"}`).Prepare()
	common(t, m, map[string]any{"Translation": core.TranslationNone})
}

func TestDecodedPosition(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := testutil.DecodeACARS(t, `{"label":"80","text":"3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ\r\n/POS N40123W075456/ALT +35000/FOB 123/UTC 1200"}`).Prepare()
	common(t, m, map[string]any{"DecodedPositionSource": "label 80", "DecodedAltitudeFeet": 35000})
	lat, lon := core.GetAPMessageCommonFieldAsFloat64(m, "DecodedLatitude"), core.GetAPMessageCommonFieldAsFloat64(m, "DecodedLongitude")
	if lat < 40 || lat > 41 || lon > -75 || lon < -76 {
		t.Errorf("position %v %v", lat, lon)
	}
	// No position, no fields: 0 is a place.
	m = testutil.DecodeACARS(t, `{"label":"QQ","text":"KAAAKBBB1200"}`).Prepare()
	for _, name := range core.PositionFieldNames {
		if v, ok := m[core.ACARSProcessorPrefix+name]; ok {
			t.Errorf("%s = %v", name, v)
		}
	}
}

func TestDecodedTimes(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := testutil.DecodeACARS(t, `{"label":"QQ","text":"KAAAKBBB1200"}`).Prepare()
	common(t, m, map[string]any{"WheelsOffTime": "1200", "GateOutTime": ""})
	m = testutil.DecodeACARS(t, `{"label":"QQ","wloff":"1159","text":"KAAAKBBB1200"}`).Prepare()
	common(t, m, map[string]any{"WheelsOffTime": "1159"})
}

func TestNewPosition(t *testing.T) {
	for _, c := range [][2]float64{{0, 0}, {91, 0}, {0, 181}} {
		if p := core.NewPosition(c[0], c[1], "x"); p != nil {
			t.Errorf("%v was taken", c)
		}
	}
}

// Label 80 also gives a position in decimal degrees, which the Airframes
// decoder reads as degrees and minutes.
func TestDecimalPosition(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := testutil.DecodeACARS(t, `{"label":"80","text":"3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ/POS N 31.500W 82.250/ALT 36000/MCH ----/FOB 39/ETA 0601"}`).Prepare()
	common(t, m, map[string]any{"DecodedLatitude": 31.5, "DecodedLongitude": -82.25})
	if text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText"); !strings.Contains(text, "Aircraft Position: 31.500 N, 82.250 W") {
		t.Error(text)
	}
}

// adscReport is a made-up ADS-C basic report at 45,-90 and 35000 feet, as a
// downlink with a good or bad checksum.
func adscReport(good bool) string {
	var bits []byte
	// A signed field of that many bits, most significant first.
	add := func(value, width int) {
		for i := width - 1; i >= 0; i-- {
			bits = append(bits, byte(value>>i&1))
		}
	}
	add(45<<20/180, 21)
	add(-90<<20/180, 21)
	add(35000/4, 16)
	add(0, 15)
	add(0, 7)
	data := []byte{7}
	for i := 0; i < len(bits); i += 8 {
		var b byte
		for _, bit := range bits[i : i+8] {
			b = b<<1 | bit
		}
		data = append(data, b)
	}
	runes := []rune("ADS.N999ZZ")
	for _, b := range data {
		runes = append(runes, rune(b))
	}
	crc := core.CRCGenibus(string(runes))
	if !good {
		crc ^= 1
	}
	return fmt.Sprintf("/AKLCDYA.ADS.N999ZZ%X%04X", data, crc)
}

// An ADS-C report only the Airframes decoder reads counts as ADS-C, and gives
// no position when its checksum does not match.
func TestAirframesADSC(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	message := func(good bool) core.APMessage {
		return testutil.DecodeACARS(t, `{"label":"B6","block_id":"1","text":"`+adscReport(good)+`"}`).Prepare()
	}
	m := message(true)
	common(t, m, map[string]any{"Kind": core.KindADSC, "DecodedPositionSource": core.KindADSC, "DecodedAltitudeFeet": 35000})
	if lat, lon := core.GetAPMessageCommonFieldAsFloat64(m, "DecodedLatitude"), core.GetAPMessageCommonFieldAsFloat64(m, "DecodedLongitude"); lat != 45 || lon != -90 {
		t.Errorf("position %v %v", lat, lon)
	}
	m = message(false)
	common(t, m, map[string]any{"Kind": core.KindACARS, "Translation": core.TranslationDone})
	for _, name := range core.PositionFieldNames {
		if v, ok := m[core.ACARSProcessorPrefix+name]; ok {
			t.Errorf("bad checksum: %s = %v", name, v)
		}
	}
	if text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText"); !strings.Contains(text, "CRC failed") || strings.Contains(text, "45.000") || strings.Contains(text, "35000") {
		t.Errorf("bad checksum: %s", text)
	}
}

// A degree under 10 may be padded with a space, or two decimals be given.
func TestDecimalPositionUnderTen(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for position, want := range map[string][2]float64{
		"N 51.500W  8.250": {51.5, -8.25}, "N 51.500W 008.250": {51.5, -8.25}, "N 51.500E  0.250": {51.5, 0.25},
		"N  5.500W 82.250": {5.5, -82.25}, "S  5.500E  8.250": {-5.5, 8.25}, "N 31.50W 82.25": {31.5, -82.25},
	} {
		m := said("80", "3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ\r\n/POS "+position+"/ALT 36000/FOB 39/ETA 0601")
		if m[core.ACARSProcessorPrefix+"DecodedLatitude"] != want[0] || m[core.ACARSProcessorPrefix+"DecodedLongitude"] != want[1] {
			t.Errorf("%s: %v %v", position, m[core.ACARSProcessorPrefix+"DecodedLatitude"], m[core.ACARSProcessorPrefix+"DecodedLongitude"])
		}
	}
}

// The decimal position may also end its line or the text.
func TestDecimalPositionEndings(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for _, end := range []string{"", `\r\nFOB 39`} {
		m := testutil.DecodeACARS(t, `{"label":"80","text":"3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ/POS N 31.500W 82.250`+end+`"}`).Prepare()
		common(t, m, map[string]any{"DecodedLatitude": 31.5, "DecodedLongitude": -82.25})
	}
}

// Whoever sends a message chooses its label, and a coloured log goes to a
// terminal as it is.
func TestALabelCannotCommandTheTerminal(t *testing.T) {
	coloured := true
	old := core.Settings.ColorOutput
	core.Settings.ColorOutput = &coloured
	core.ConfigureLogging()
	t.Cleanup(func() { core.Settings.ColorOutput = old; core.ConfigureLogging() })
	logged := testutil.CaptureLogs(t)
	core.Translate("\x1b[2J", strings.Repeat("A", core.DecodeMaxInput+1), "", "")
	if out := logged.String(); !strings.Contains(out, "unable to decode") || strings.Contains(out, "\x1b[2J") {
		t.Errorf("logged %q, want the reason, and the label with its escape written out", out)
	}
}

// h1 is an H1 text with its checksum.
func h1(text string) string { return text + fmt.Sprintf("%04X", core.CRCGenibus(text)) }

// A report is often sent long after it was written. Its position is not where
// the aircraft is then, and what ADS-B says is. The words keep it, with its time.
func TestOldPosition(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	report := func(clock, date string) string {
		return h1("POSN30300W081450,ABCDE,010203,350,FGHIJ,010204,KLMNO,M50,27050,10/TS" + clock + "," + date)
	}
	const flightReport = "70001,0001,B737-700,260101,XX0001,KAAA,KBBB,0123,SW0001\r\n02.03.04,CR,1000,35012,250.1,.780,-50.5,-23.1,N3030.0,W08145.0,120000"
	const cruise = "A02/A32002,1,1/CCN999ZZ,JAN01,020304,KAAA,KBBB,0001/X6100,W0818,N305,0100,270,100,8000/"
	const autpos = "010001/AUTPOS/LLD N303000 W0814500 \r\n/ALT 012048/SAT -050\r\n/WND 270100/TAT -025/TAS 0450/CRZ 0780\r\n/FOB 012345\r\n/DAT 010126/TIM 020304"
	// The outside decoder reads no temperature with a plus.
	ownAutpos := strings.Replace(autpos, "SAT -050", "SAT +050", 1)
	for name, c := range map[string]struct {
		text, received string
		// The time the words give an old one, "" for one that is not.
		old string
	}{
		"a minute":                         {report("025900", "231226"), "2026-12-23T03:00:00Z", ""},
		"five minutes":                     {report("025500", "231226"), "2026-12-23T03:00:00Z", ""},
		"over five minutes":                {report("025459", "231226"), "2026-12-23T03:00:00Z", "02:54"},
		"three hours":                      {report("000000", "231226"), "2026-12-23T03:00:00Z", "00:00"},
		"three minutes, over midnight":     {report("235900", "221226"), "2026-12-23T00:02:00Z", ""},
		"twelve minutes, over midnight":    {report("235000", "221226"), "2026-12-23T00:02:00Z", "23:50"},
		"ahead":                            {report("030600", "231226"), "2026-12-23T03:00:00Z", ""},
		"ahead, over midnight":             {report("000600", "241226"), "2026-12-23T23:59:00Z", ""},
		"eight hours ahead":                {report("110000", "231226"), "2026-12-23T03:00:00Z", ""},
		"now, with a date 1,024 weeks off": {report("025900", "090507"), "2026-12-23T03:00:00Z", ""},
		"old, with a date 1,024 weeks off": {report("000000", "090507"), "2026-12-23T03:00:00Z", "00:00"},
		"no time in the message":           {h1("POSN30300W081450,ABCDE,010203,350,FGHIJ,010204,KLMNO,M50,27050,10"), "2026-12-23T03:00:00Z", ""},
		"our own form, now":                {flightReport, "2026-12-23T02:04:00Z", ""},
		"our own form, old":                {flightReport, "2026-12-23T03:00:00Z", "02:03"},
		"a cruise report, now":             {cruise, "2026-12-23T02:04:00Z", ""},
		"a cruise report, old":             {cruise, "2026-12-23T03:00:00Z", "02:03"},
		"label 16, now":                    {autpos, "2026-12-23T02:04:00Z", ""},
		"label 16, old":                    {autpos, "2026-12-23T03:00:00Z", "02:03"},
		"label 16, our own form, now":      {ownAutpos, "2026-12-23T02:04:00Z", ""},
		"label 16, our own form, old":      {ownAutpos, "2026-12-23T03:00:00Z", "02:03"},
		"label 16, no wind, old":           {strings.Replace(ownAutpos, "270100", "******", 1), "2026-12-23T03:00:00Z", "02:03"},
		// The words are cut at their limit, after the time.
		"a long report, old": {h1("POSN30300W081450,ABCDE,010203,350,FGHIJ,010204,KLMNO,M50,27050,10/TS025459,231226/FPN/RP:DA:KAAA:AA:KBBB:F:" + strings.Repeat("ABCDE..FGHIJ..KLMNO..", 60) + "PQRST"), "2026-12-23T03:00:00Z", "02:54"},
	} {
		at, err := time.Parse(time.RFC3339, c.received)
		if err != nil {
			t.Fatal(err)
		}
		label := "H1"
		if strings.Contains(c.text, "AUTPOS") {
			label = "16"
		}
		quoted, _ := json.Marshal(c.text)
		m := testutil.DecodeACARS(t, fmt.Sprintf(`{"timestamp":%d,"label":"%s","block_id":"1","flight":"XX0001","msgno":"D01A","tail":".N999ZZ","text":%s}`, at.Unix(), label, quoted)).Prepare()
		m[core.ACARSProcessorPrefix+"AircraftLatitude"], m[core.ACARSProcessorPrefix+"AircraftLongitude"] = 35.5, -81.75
		if p := core.SightingOf(m).Position(); p == nil || (p.Source == core.SourceADSB) != (c.old != "") {
			t.Errorf("%s: the aircraft is at %+v", name, p)
		}
		for _, field := range core.PositionFieldNames {
			if _, ok := m[core.ACARSProcessorPrefix+field]; ok && c.old != "" {
				t.Errorf("%s: has %s", name, field)
			}
		}
		text := core.GetAPMessageCommonFieldAsString(m, "TranslatedText")
		_, position, found := strings.Cut(text, "\nAircraft Position: 30.500 N, 81.")
		if !found {
			t.Errorf("%s: the words have no position: %s", name, text)
		}
		_, next, _ := strings.Cut(position, "\n")
		next, _, _ = strings.Cut(next, "\n")
		if said, ok := strings.CutPrefix(next, "Time of This Position: "); ok != (c.old != "") || strings.TrimSuffix(said, " UTC") != c.old && ok {
			t.Errorf("%s: %s", name, text)
		}
	}
}
