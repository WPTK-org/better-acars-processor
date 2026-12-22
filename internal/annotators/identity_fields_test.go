package annotators_test

import (
	"regexp"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// A field that reads like it names the aircraft or the flight has to be one
// core.Identities knows, or redaction leaves it in the text.
func TestIdentityFieldsAreKnown(t *testing.T) {
	identifying := regexp.MustCompile(`(?i)(hex|icao|registration|tail|callsign|flight|mode_?s)[^.]*$`)
	// These name an airline, an airport, a type or the weather.
	others := regexp.MustCompile(`(AirlineICAO|FlightAirline|FlightCategory|ICAOCode|ICAOType)$`)
	for _, a := range (&annotators.AnnotateStep{}).Modules() {
		for _, sample := range a.Samples() {
			for key, value := range core.FormatAsAPMessage(sample, a.Name()) {
				if _, text := value.(string); !text || !identifying.MatchString(key) || others.MatchString(key) {
					continue
				}
				if len(core.Identities(core.APMessage{key: "x"})) == 0 {
					t.Errorf("%s is not known to core.Identities", key)
				}
			}
		}
	}
}
