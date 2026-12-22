package annotators_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestADSBdb(t *testing.T) {
	f := testutil.ADSBdbServer(t)
	a, s := annotators.ADSBdbAnnotator{Enabled: true, URL: f.URL}, core.NewStore()
	for range 2 {
		m, err := a.Annotate(s, testutil.FlightMessage("N00001", "DL0042"))
		if err != nil {
			t.Fatal(err)
		}
		for field, want := range map[string]any{
			"ADSBdbAnnotator.Aircraft.ICAOType":          "EX10",
			"ADSBdbAnnotator.Route.Origin.ICAOCode":      "KAAA",
			"ADSBdbAnnotator.Route.Origin.Latitude":      1.5,
			"ADSBdbAnnotator.Route.Destination.ICAOCode": "KBBB",
			"ADSBdbAnnotator.Route.Airline.Name":         "Example Air",
			"ADSBdbAnnotator.Credit":                     "Data: adsbdb https://www.adsbdb.com",
		} {
			if m[field] != want {
				t.Errorf("%s = %v, want %v", field, m[field], want)
			}
		}
		// What adsbdb did not send is not there.
		if v, ok := m["ADSBdbAnnotator.Route.Destination.Latitude"]; ok {
			t.Errorf("Destination.Latitude = %v", v)
		}
	}
	if got := strings.Join(askedFor(f), " "); got != "/v0/aircraft/N00001 /v0/callsign/DAL42" {
		t.Errorf("asked for %q", got)
	}
}

// An aircraft or callsign adsbdb does not know adds nothing, is no error and is
// not asked about again.
func TestADSBdbUnknown(t *testing.T) {
	f := testutil.ADSBdbServer(t)
	a, s := annotators.ADSBdbAnnotator{Enabled: true, URL: f.URL}, core.NewStore()
	for range 2 {
		m := testutil.FlightMessage("N00002", "UA0007")
		m[core.ACARSProcessorPrefix+"ICAO"] = "ABC123"
		got, err := a.Annotate(s, m)
		if err != nil {
			t.Fatal(err)
		}
		for key := range got {
			if strings.HasPrefix(key, "ADSBdbAnnotator.") {
				t.Errorf("added %s", key)
			}
		}
	}
	if got := len(f.All()); got != 3 {
		t.Errorf("%d requests, want hex, registration and callsign once: %q", got, askedFor(f))
	}
}

// The Airline annotator's answer, with the user's codes, is what is sent.
func TestADSBdbUsesTheAirlineAnnotator(t *testing.T) {
	f := testutil.ADSBdbServer(t)
	m := testutil.FlightMessage("", "DL0042")
	m[core.ACARSProcessorPrefix+"FlightNumberICAO"] = "XYZ42"
	if _, err := (annotators.ADSBdbAnnotator{Enabled: true, URL: f.URL}).Annotate(core.NewStore(), m); err != nil {
		t.Fatal(err)
	}
	if got := askedFor(f); len(got) != 1 || got[0] != "/v0/callsign/XYZ42" {
		t.Errorf("asked for %q", got)
	}
}

// The user's codes apply even when the Airline annotator does not pass on the
// field it made with them.
func TestADSBdbUsesTheUsersCodes(t *testing.T) {
	f := testutil.ADSBdbServer(t)
	step := annotators.AnnotateStep{
		Airline: annotators.AirlineAnnotator{Enabled: true, Codes: map[string]string{"dl": "xyz"}, SelectedFields: []string{"AirlineAnnotator.AirlineName"}},
		ADSBdb:  annotators.ADSBdbAnnotator{Enabled: true, URL: f.URL},
	}
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{{Annotate: step}}})
	step.Annotate(core.NewStore(), testutil.FlightMessage("", "DL0042"))
	if got := askedFor(f); len(got) != 1 || got[0] != "/v0/callsign/XYZ42" {
		t.Errorf("asked for %q", got)
	}
}

// A registration in the flight field is not asked about as a callsign.
func TestADSBdbDoesNotAskForARegistrationAsACallsign(t *testing.T) {
	f := testutil.ADSBdbServer(t)
	if _, err := (annotators.ADSBdbAnnotator{Enabled: true, URL: f.URL}).Annotate(core.NewStore(), testutil.FlightMessage("", "N999AP")); err != nil {
		t.Fatal(err)
	}
	if got := askedFor(f); len(got) != 0 {
		t.Errorf("asked for %q", got)
	}
}
