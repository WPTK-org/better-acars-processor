package receivers_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// A callsign of no usual shape is hidden with a gap in it too.
func TestRedactHidesAnUnusualCallsignSpaced(t *testing.T) {
	for flight, text := range map[string]string{"HAWK12": "AS HAWK 12 OK", "BAW7Q2": "AS BAW 7Q2 OK"} {
		testutil.AssertHidden(t, text, redactedText(flight, text), strings.Fields(text)[1]+" "+strings.Fields(text)[2])
	}
}

// What a service sends that names nothing is not looked for.
func TestRedactIgnoresWhatNamesNothing(t *testing.T) {
	long := strings.Repeat("QWERTY", 5)
	text := "FUEL 000 AT 100 " + long + " OK"
	for _, id := range []core.Identity{
		{Flight: "000"}, {Flight: "0000"}, {Flight: "DL000"}, {Flight: "DAL0000A"}, {Flight: long}, {Tail: long},
	} {
		got := receivers.RedactStep{Enabled: true}.Apply(core.APMessage{core.ACARSProcessorPrefix + "MessageText": text}, id)
		if sent := got[core.ACARSProcessorPrefix+"MessageText"]; sent != text {
			t.Errorf("%+v: %q", id, sent)
		}
	}
}
