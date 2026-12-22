package main

import (
	"strings"
	"testing"
)

func TestTranslateAirframes(t *testing.T) {
	useConfig(t, Config{})
	m := decodeACARS(t, `{"label":"80","text":"3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ\r\n/POS N40123W075456/ALT +35000/FOB 123/UTC 1200"}`).Prepare()
	common(t, m, map[string]any{"Translation": translationDone, "DepartureAirport": "KAAA", "DestinationAirport": "KBBB"})
	text := GetAPMessageCommonFieldAsString(m, "TranslatedText")
	for _, want := range []string{"Position Report", "Altitude: 35000 feet", "Fuel On Board: 123"} {
		if !strings.Contains(text, want) {
			t.Errorf("TranslatedText lacks %q:\n%s", want, text)
		}
	}
	vdlm2 := decodeVDLM2(t, `{"vdl2":{"avlc":{"acars":{"label":"QQ","msg_text":"KAAAKBBB1200"}}}}`).Prepare()
	common(t, vdlm2, map[string]any{"Translation": translationDone, "DepartureAirport": "KAAA", "DestinationAirport": "KBBB"})
}

// What the receiver's decoder said stays.
func TestTranslationKeepsFeedAirports(t *testing.T) {
	useConfig(t, Config{})
	m := decodeACARS(t, `{"label":"QQ","depa":"KCCC","text":"KAAAKBBB1200"}`).Prepare()
	common(t, m, map[string]any{"DepartureAirport": "KCCC", "DestinationAirport": "KBBB"})
}

func TestUntranslated(t *testing.T) {
	useConfig(t, Config{})
	for _, data := range []string{`{}`, `{"label":"H1","text":"#DFB A1B2C3 004,00012,QX9"}`} {
		common(t, decodeACARS(t, data).Prepare(), map[string]any{"Translation": translationNone, "TranslatedText": ""})
	}
}

// The decoders see the line endings; MessageText does not have them.
func TestOriginalTextKept(t *testing.T) {
	useConfig(t, Config{})
	m := decodeACARS(t, `{"text":"one\r\ntwo"}`)
	if m.MessageText != "one\ntwo" || m.OriginalText != "one\r\ntwo" {
		t.Errorf("%q %q", m.MessageText, m.OriginalText)
	}
	if plain := decodeACARS(t, `{"text":"one"}`); plain.OriginalText != "" {
		t.Errorf("OriginalText %q for text that did not change", plain.OriginalText)
	}
}

func TestPlainLanguage(t *testing.T) {
	useConfig(t, Config{})
	for text, want := range map[string]string{
		"SMOOTH RIDE UP HERE":  translationPlain,
		"Y,N,Y,KAAA,000000,Q1": translationNone,
	} {
		m := decodeACARS(t, `{"label":"81","text":"`+text+`"}`).Prepare()
		common(t, m, map[string]any{"Translation": want})
	}
	m := decodeACARS(t, `{"label":"H1","text":"OIL PRESSURE VALIDATED FOR ENGINE"}`).Prepare()
	common(t, m, map[string]any{"Translation": translationNone})
}
