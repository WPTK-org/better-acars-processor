package main

import (
	"net/http"
	"strings"
	"testing"
)

const (
	madeUpAircraft = `{"response":{"aircraft":{"type":"Example 100","icao_type":"EX10","registration":"N00001","registered_owner":"Example Owner"}}}`
	madeUpRoute    = `{"response":{"flightroute":{"callsign":"DAL42","callsign_icao":"DAL42","callsign_iata":"DL42","airline":{"name":"Example Air"},"origin":{"icao_code":"KAAA","latitude":1.5},"destination":{"icao_code":"KBBB"}}}}`
)

func adsbdbServer(t *testing.T) *fakeServer {
	t.Helper()
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/aircraft/N00001":
			_, _ = w.Write([]byte(madeUpAircraft))
		case "/v0/callsign/DAL42":
			_, _ = w.Write([]byte(madeUpRoute))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"response":"unknown"}`))
		}
	}
	return f
}

func flightMessage(tail, flight string) APMessage {
	m := receivedMessage()
	m[ACARSProcessorPrefix+"TailCode"] = tail
	m[ACARSProcessorPrefix+"FlightNumber"] = flight
	return m
}

func TestADSBdb(t *testing.T) {
	f := adsbdbServer(t)
	a, s := ADSBdbAnnotator{Enabled: true, URL: f.URL}, newStore()
	for range 2 {
		m, err := a.Annotate(s, flightMessage("N00001", "DL0042"))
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
	f := adsbdbServer(t)
	a, s := ADSBdbAnnotator{Enabled: true, URL: f.URL}, newStore()
	for range 2 {
		m := flightMessage("N00002", "UA0007")
		m[ACARSProcessorPrefix+"ICAO"] = "ABC123"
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
	if got := len(f.all()); got != 3 {
		t.Errorf("%d requests, want hex, registration and callsign once: %q", got, askedFor(f))
	}
}

// The Airline annotator's answer, with the user's codes, is what is sent.
func TestADSBdbUsesTheAirlineAnnotator(t *testing.T) {
	f := adsbdbServer(t)
	m := flightMessage("", "DL0042")
	m[ACARSProcessorPrefix+"FlightNumberICAO"] = "XYZ42"
	if _, err := (ADSBdbAnnotator{Enabled: true, URL: f.URL}).Annotate(newStore(), m); err != nil {
		t.Fatal(err)
	}
	if got := askedFor(f); len(got) != 1 || got[0] != "/v0/callsign/XYZ42" {
		t.Errorf("asked for %q", got)
	}
}

// The user's codes apply even when the Airline annotator does not pass on the
// field it made with them.
func TestADSBdbUsesTheUsersCodes(t *testing.T) {
	f := adsbdbServer(t)
	step := AnnotateStep{
		Airline: AirlineAnnotator{Enabled: true, Codes: map[string]string{"dl": "xyz"}, SelectedFields: []string{"AirlineAnnotator.AirlineName"}},
		ADSBdb:  ADSBdbAnnotator{Enabled: true, URL: f.URL},
	}
	useConfig(t, Config{Steps: []ProcessingStep{{Annotate: step}}})
	step.Annotate(newStore(), flightMessage("", "DL0042"))
	if got := askedFor(f); len(got) != 1 || got[0] != "/v0/callsign/XYZ42" {
		t.Errorf("asked for %q", got)
	}
}

// A registration in the flight field is not asked about as a callsign.
func TestADSBdbDoesNotAskForARegistrationAsACallsign(t *testing.T) {
	f := adsbdbServer(t)
	if _, err := (ADSBdbAnnotator{Enabled: true, URL: f.URL}).Annotate(newStore(), flightMessage("", "N999AP")); err != nil {
		t.Fatal(err)
	}
	if got := askedFor(f); len(got) != 0 {
		t.Errorf("asked for %q", got)
	}
}
