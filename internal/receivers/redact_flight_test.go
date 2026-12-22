package receivers_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
)

// The message's own flight number is hidden however its airline and number are
// split, and when it stands on its own, however short.
func TestRedactHidesTheOwnFlightNumberHoweverSplit(t *testing.T) {
	p := core.ACARSProcessorPrefix
	redact := func(flight, text string) string {
		got := receivers.RedactStep{Enabled: true}.Apply(core.APMessage{p + "FlightNumber": flight, p + "MessageText": text},
			receivers.OtherForms(core.NewStore(), flight)...)
		return got[p+"MessageText"].(string)
	}
	separators := []string{"/", ":", ",", "  ", " - ", " / ", ", ", "\n\n", "_", "#"}
	for _, number := range []string{"7", "42", "815"} {
		// United is UA and UAL; each form names the flight of the other.
		for _, own := range []string{"UA" + number, "UAL" + number, "UA000" + number} {
			for _, airline := range []string{"UA", "UAL", "ual"} {
				for _, sep := range separators {
					for _, written := range []string{number, "0" + number} {
						text := "RE " + airline + sep + written + " OK"
						if got := redact(own, text); strings.Contains(got, number) {
							t.Errorf("own %s, %q: %q", own, text, got)
						}
					}
				}
			}
			for _, text := range []string{"RE " + number + " OK", number, "RE 00" + number + ".", "GATE FOR " + number + "/KAAA"} {
				if got := redact(own, text); strings.Contains(got, number) {
					t.Errorf("own %s, alone in %q: %q", own, text, got)
				}
			}
		}
		// With letters, written apart from the number.
		for _, own := range []string{"UA" + number + "A", "UAL" + number + "A"} {
			for _, text := range []string{
				"RE " + number + "-A OK", number + " A", "RE " + number + "/A", "RE UA" + number + "-A OK", "RE UAL/" + number + "-A", "RE UA - " + number + "A",
			} {
				got := redact(own, text)
				if strings.Contains(got, number) || regexp.MustCompile(`\bA\b`).MatchString(got) {
					t.Errorf("own %s, %q: %q", own, text, got)
				}
			}
		}
	}
	// Another number stays, and so does the same one inside a longer one.
	if got := redact("UA42", "BAY 420 AT 1420 OR 24"); got != "BAY 420 AT 1420 OR 24" {
		t.Errorf("%q", got)
	}
}

// Looking for the looser forms takes nothing from what the rest recognises in
// what is glued to something hidden.
func TestRedactLooserFormsRevealNothing(t *testing.T) {
	p := core.ACARSProcessorPrefix
	for flight, text := range map[string]string{
		"UA5":  "A@B.INVALID5K",
		"UA1":  "N12345/1A",
		"UA42": "123456AB42",
	} {
		got := receivers.RedactStep{Enabled: true}.Apply(core.APMessage{p + "FlightNumber": flight, p + "MessageText": text})[p+"MessageText"].(string)
		if left := strings.ReplaceAll(got, receivers.Redacted, ""); strings.ContainsAny(left, "AKB") {
			t.Errorf("%s in %q: %q", flight, text, got)
		}
	}
}
