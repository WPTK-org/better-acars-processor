package annotators_test

import (
	"regexp"
	"slices"
	"strings"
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

// A field that reads like it names an owner or an operator has to be one
// core.IsOwnerField knows, or HideOwnerNamesFromPublic sends it to a public
// receiver.
func TestOwnerFieldsAreKnown(t *testing.T) {
	naming := regexp.MustCompile(`(?i)(owner|operat|airline|lessee|lessor|customer|company|carrier|person|pilot)`)
	// These hold a code or a country, which are not names.
	others := regexp.MustCompile(`(OwnerCountry|OperatorFlagCode|Airline\.?(ICAO|IATA))$`)
	known := 0
	for _, a := range (&annotators.AnnotateStep{}).Modules() {
		for _, sample := range a.Samples() {
			for key, value := range core.FormatAsAPMessage(sample, a.Name()) {
				// Without the name of the annotator, which may be such a word itself.
				field := strings.TrimPrefix(key, a.Name()+".")
				if _, text := value.(string); !text || !naming.MatchString(field) || others.MatchString(field) {
					continue
				}
				if known++; !core.IsOwnerField(key) {
					t.Errorf("%s is not known to core.IsOwnerField", key)
				}
			}
		}
	}
	if known == 0 {
		t.Error("no field was looked at")
	}
}

// Every field of the Airframes annotator is either one that says where a flight
// goes, which no public receiver is sent, or one named here.
func TestAirframesFieldsAreDecided(t *testing.T) {
	sent := []string{"TypeCode", "Manufacturer", "Model", "Airline", "Credit"}
	a := annotators.AirframesAnnotator{}
	fields := map[string]bool{}
	for _, sample := range a.Samples() {
		for key := range core.FormatAsAPMessage(sample, a.Name()) {
			fields[strings.TrimPrefix(key, a.Name()+".")] = true
		}
	}
	for field := range fields {
		if slices.Contains(sent, field) == slices.Contains(annotators.AirframesRouteFields, field) {
			t.Errorf("%s: put it into AirframesRouteFields if it says anything of where a flight goes, and else into this test", field)
		}
	}
	for _, field := range slices.Concat(sent, annotators.AirframesRouteFields) {
		if !fields[field] {
			t.Errorf("there is no field %s", field)
		}
	}
}
