package core

import (
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
)

// A part of the decoder that fails answers like one that does not know the
// message. The log at debug level tells the two apart.
func TestDecoderPluginFailureIsLogged(t *testing.T) {
	broken, err := NewAirframesDecoder(`globalThis.decodeMessage = (label) => JSON.stringify({decoded: false, decoder: {name: "none"},
		error: label == "20" ? "Decoder plugin failed: label-20-pos (TypeError: made up)" : "No known decoder plugin for this message"})`)
	if err != nil {
		t.Fatal(err)
	}
	old, out, level := Airframes, log.StandardLogger().Out, log.GetLevel()
	t.Cleanup(func() { Airframes = old; log.SetOutput(out); log.SetLevel(level) })
	Airframes = func() (*airframesDecoder, error) { return broken, nil }
	var logs strings.Builder
	log.SetOutput(&logs)
	log.SetLevel(log.DebugLevel)
	Translate("80", "MADE UP", FromAircraft, "")
	if got := logs.String(); got != "" {
		t.Errorf("a message that no part knows: %q", got)
	}
	Translate("20", "MADE UP", FromAircraft, "")
	if got := logs.String(); !strings.Contains(got, "level=debug") || !strings.Contains(got, "label-20-pos (TypeError: made up)") {
		t.Errorf("a part that failed: %q", got)
	}
}
