package main

import (
	"net/http"
	"strings"
	"testing"
)

// pointADSBAt sends ADS-B Exchange lookups to a fake server.
func pointADSBAt(t *testing.T, f *fakeServer) {
	t.Helper()
	old := adsbapiv2
	adsbapiv2 = f.URL + "/v2/%s"
	t.Cleanup(func() { adsbapiv2 = old })
}

func TestADSBExchangeHangUpIsAnError(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	pointADSBAt(t, f)
	a := ADSBExchangeAnnotator{APIKey: "made-up"}
	if _, err := a.Annotate(receivedMessage()); err == nil {
		t.Error("no error when the server hangs up")
	}
}

// serveJSON is a fake server that answers every request with body.
func serveJSON(t *testing.T, body string) *fakeServer {
	t.Helper()
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }
	return f
}

func TestTar1090AircraftOnTheGround(t *testing.T) {
	f := serveJSON(t, `{"aircraft":[{"r":"N00009","alt_baro":"ground"},{"r":"N-00001","alt_baro":"ground","squawk":"1200"}]}`)
	m, err := Tar1090Annotator{URL: f.URL}.Annotate(receivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	if got := m["Tar1090Annotator.Squawk"]; got != "1200" {
		t.Errorf("Squawk = %v, want 1200", got)
	}
	if got, ok := m[ACARSProcessorPrefix+"AircraftBarometerAltitudeFeet"]; ok {
		t.Errorf("altitude on the ground = %v, want none", got)
	}
}

func TestADSBExchangeAltitudeOnTheGround(t *testing.T) {
	pointADSBAt(t, serveJSON(t, `{"ac":[{"r":"N00001","alt_baro":"ground","squawk":"1200"}]}`))
	m, err := ADSBExchangeAnnotator{APIKey: "made-up"}.Annotate(receivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := m["ADSBExchangeAnnotator.Aircraft.[0].AltimeterBarometerFeet"]; ok {
		t.Errorf("altitude on the ground = %v, want none", got)
	}
}

// A field the service did not send must not turn into a zero.
func TestAbsentValuesGiveNoFields(t *testing.T) {
	aircraft := `{"r":"N00001","hex":"abc123","gs":null}`
	f := serveJSON(t, `{"aircraft":[`+aircraft+`]}`)
	tar, err := Tar1090Annotator{URL: f.URL}.Annotate(receivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	pointADSBAt(t, serveJSON(t, `{"ac":[`+aircraft+`,{"r":"N00002","lat":1,"lon":2,"gs":3}]}`))
	adsb, err := ADSBExchangeAnnotator{APIKey: "made-up"}.Annotate(receivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	for name, m := range map[string]APMessage{"tar1090": tar, "adsb": adsb} {
		for key := range m {
			for _, field := range []string{"Altitude", "GsFIXME", "GroundSpeed", "Squawk"} {
				if strings.Contains(key, field) {
					t.Errorf("%s: %s = %v, want no such field", name, key, m[key])
				}
			}
		}
	}
	if tar["Tar1090Annotator.Hex"] != "abc123" || adsb["ADSBExchangeAnnotator.Aircraft.[0].HexCode"] != "abc123" {
		t.Error("the fields that were sent are missing")
	}
}
