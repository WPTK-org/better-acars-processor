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

// redactedText is text as redaction leaves it for a message of this flight.
func redactedText(flight, text string) string {
	p := core.ACARSProcessorPrefix
	got := receivers.RedactStep{Enabled: true}.Apply(core.APMessage{p + "FlightNumber": flight, p + "MessageText": text},
		receivers.OtherForms(core.NewStore(), flight)...)
	return got[p+"MessageText"].(string)
}

func TestRedactHidesTheOwnFlightNumberInItsOtherShapes(t *testing.T) {
	for name, c := range map[string]struct {
		flights, texts []string
		// What may not be left of a text.
		leaks string
	}{
		"a suffix the text leaves out": {
			[]string{"UA42A", "UAL42A"},
			[]string{"RE UAL 42 OK", "RE UA/42 OK", "RE UA - 0042.", "RE 42 OK", "42", "RE UA42 OK"},
			"42",
		},
		"no airline code": {
			[]string{"42", "0042"},
			[]string{"RE 42 OK", "42", "RE 0042 OK", "RE FOR 042/KAAA"},
			"42",
		},
		"no airline code, with a suffix": {[]string{"0042A"}, []string{"RE 42A OK", "RE 42-A OK", "RE 42 OK"}, "42"},
		"broken across a line": {
			[]string{"UA815", "UAL815", "815", "UA815A"},
			[]string{"RE UA81\r\n5 OK", "RE UAL8\n15 OK", "RE U\r\nA815", "RE UA 0\r\n81 \r\n 5", "RE 81\r\n5 OK", "RE 8\n1\n5"},
			"5",
		},
		"letters apart, one after another": {
			[]string{"UA42A"},
			[]string{"42-A42-A", "42-A 42-A", "RE 42/A42/A42/A", "UA42-AUA42-A"},
			"A",
		},
	} {
		for _, flight := range c.flights {
			for _, text := range c.texts {
				got := redactedText(flight, text)
				if left := strings.ReplaceAll(got, receivers.Redacted, ""); strings.Contains(left, c.leaks) {
					t.Errorf("%s: %s in %q: %q", name, flight, text, got)
				}
			}
		}
	}
	// Another number stays, and so does the same one inside a longer one.
	for _, flight := range []string{"42", "UA42A"} {
		if got := redactedText(flight, "BAY 420 AT 1420 OR 24\r\n4 2X"); got != "BAY 420 AT 1420 OR 24\r\n4 2X" {
			t.Errorf("%s: %q", flight, got)
		}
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

// A suffix letter left behind would hide where the next thing to mask starts.
func TestRedactSuffixedFlightGluedToSomethingElse(t *testing.T) {
	for text, secret := range map[string]string{
		"UA/42AN123AB":     "N123AB",
		"UA/42ACAPT SMITH": "SMITH",
	} {
		if got := redactedText("UA42A", text); strings.Contains(got, secret) {
			t.Errorf("%q: %q", text, got)
		}
	}
}

func TestRedactFlightNumberWithASpaceInIt(t *testing.T) {
	for _, text := range []string{"RE UAL 42 OK", "RE UA/42 OK", "RE 42 OK"} {
		if got := redactedText("UA 42", text); strings.Contains(got, "42") {
			t.Errorf("%q: %q", text, got)
		}
	}
}
