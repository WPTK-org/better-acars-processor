package core_test

import (
	"fmt"
	"strings"
	"testing"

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
