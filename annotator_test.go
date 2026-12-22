package main

import (
	"fmt"
	"math"
	"net/http"
	"slices"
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
	if _, err := a.Annotate(newStore(), receivedMessage()); err == nil {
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
	m, err := Tar1090Annotator{URL: f.URL}.Annotate(newStore(), receivedMessage())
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
	m, err := ADSBExchangeAnnotator{APIKey: "made-up"}.Annotate(newStore(), receivedMessage())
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
	tar, err := Tar1090Annotator{URL: f.URL}.Annotate(newStore(), receivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	pointADSBAt(t, serveJSON(t, `{"ac":[`+aircraft+`,{"r":"N00002","lat":1,"lon":2,"gs":3}]}`))
	adsb, err := ADSBExchangeAnnotator{APIKey: "made-up"}.Annotate(newStore(), receivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	for name, m := range map[string]APMessage{"tar1090": tar, "adsb": adsb} {
		for key := range m {
			for _, field := range []string{"Latitude", "Longitude", "Geolocation", "Distance", "Altitude", "GsFIXME", "GroundSpeed", "Squawk"} {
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

// position is what one annotator adds for an aircraft, run after an earlier one
// has already set a position.
func bothAnnotators(t *testing.T, tarBody, adsbBody, reference string) map[string]APMessage {
	t.Helper()
	pointADSBAt(t, serveJSON(t, adsbBody))
	f := serveJSON(t, tarBody)
	tar, err := Tar1090Annotator{URL: f.URL, ReferenceGeolocation: reference}.Annotate(newStore(), receivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	adsb, err := ADSBExchangeAnnotator{APIKey: "made-up", ReferenceGeolocation: reference}.Annotate(newStore(), receivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	return map[string]APMessage{"tar1090": tar, "adsb": adsb}
}

const (
	oneDegreeNorth = `{"r":"N00001","lat":1,"lon":0}`
	distanceNm     = "ACARSProcessor.AircraftDistanceNm"
)

func TestAircraftDistanceInNauticalMiles(t *testing.T) {
	got := bothAnnotators(t, `{"aircraft":[`+oneDegreeNorth+`]}`, `{"ac":[`+oneDegreeNorth+`]}`, " 0.0, 0.0 ")
	for name, m := range got {
		nm, _ := m[distanceNm].(float64)
		km, _ := m[ACARSProcessorPrefix+"AircraftDistanceKm"].(float64)
		if nm < 59 || nm > 61 || math.Abs(nm*1.852-km) > 0.001 {
			t.Errorf("%s: %v Nm and %v km", name, nm, km)
		}
	}
}

// Not found, or found without a position, must not set a position at all.
func TestNoPositionLeavesEarlierOneAlone(t *testing.T) {
	for name, entry := range map[string]string{
		"not found":   ``,
		"no position": `{"r":"N00001"}`,
		"null island": `{"r":"N00001","lat":0,"lon":0}`,
	} {
		earlier := receivedMessage()
		earlier[ACARSProcessorPrefix+"AircraftLatitude"] = 12.0
		f := serveJSON(t, `{"aircraft":[`+entry+`]}`)
		m, err := Tar1090Annotator{URL: f.URL, ReferenceGeolocation: "1,1"}.Annotate(newStore(), earlier)
		if err != nil {
			t.Fatal(err)
		}
		pointADSBAt(t, serveJSON(t, `{"ac":[`+entry+`]}`))
		adsb, err := ADSBExchangeAnnotator{APIKey: "made-up", ReferenceGeolocation: "1,1"}.Annotate(newStore(), receivedMessage())
		if err != nil {
			t.Fatal(err)
		}
		if m[ACARSProcessorPrefix+"AircraftLatitude"] != 12.0 {
			t.Errorf("tar1090, %s: latitude = %v", name, m[ACARSProcessorPrefix+"AircraftLatitude"])
		}
		for _, got := range []APMessage{m, adsb} {
			for key, value := range got {
				if strings.Contains(key, "AircraftLongitude") || strings.Contains(key, "Distance") || strings.Contains(key, "Geolocation") {
					t.Errorf("%s: %s = %v, want no such field", name, key, value)
				}
			}
		}
	}
}

func TestBadReferenceGeolocationGivesNoDistance(t *testing.T) {
	for _, reference := range []string{"", "1", "1,east", "91,0", "0,181", "NaN,0"} {
		f := serveJSON(t, `{"aircraft":[`+oneDegreeNorth+`]}`)
		m, err := Tar1090Annotator{URL: f.URL, ReferenceGeolocation: reference}.Annotate(newStore(), receivedMessage())
		if (err == nil) != (reference == "") {
			t.Errorf("%q: error = %v", reference, err)
		}
		if _, ok := m[distanceNm]; ok {
			t.Errorf("%q: distance = %v, want none", reference, m[distanceNm])
		}
		if m[ACARSProcessorPrefix+"AircraftLatitude"] != 1.0 {
			t.Errorf("%q: the position is missing", reference)
		}
	}
}

func TestTar1090LastPosition(t *testing.T) {
	f := serveJSON(t, `{"aircraft":[{"r":"N00001","lastPosition":{"lat":1,"lon":2,"seen_pos":90}}]}`)
	m, err := Tar1090Annotator{URL: f.URL}.Annotate(newStore(), receivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	if m[ACARSProcessorPrefix+"AircraftLatitude"] != 1.0 || m["Tar1090Annotator.SeenPosition"] != 90.0 {
		t.Errorf("latitude %v, age %v", m[ACARSProcessorPrefix+"AircraftLatitude"], m["Tar1090Annotator.SeenPosition"])
	}
}

func TestTar1090URL(t *testing.T) {
	for _, suffix := range []string{"", "/", "/tar1090/"} {
		f := serveJSON(t, `{}`)
		if _, err := (Tar1090Annotator{URL: f.URL + suffix}).Annotate(newStore(), receivedMessage()); err != nil {
			t.Fatal(err)
		}
		want := strings.TrimSuffix(suffix, "/") + "/data/aircraft.json"
		if got := onlyRequest(t, f); got.Path != want {
			t.Errorf("%q: asked for %q, want %q", suffix, got.Path, want)
		}
	}
}

// alt_geom is the altitude; nic_baro is an integrity flag.
func TestADSBExchangeAltitude(t *testing.T) {
	pointADSBAt(t, serveJSON(t, `{"ac":[{"r":"N00001","alt_geom":35100,"alt_baro":35000,"nic_baro":1}]}`))
	m, err := ADSBExchangeAnnotator{APIKey: "made-up"}.Annotate(newStore(), receivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	if got := m[ACARSProcessorPrefix+"AircraftAltitudeFeet"]; got != 35100.0 {
		t.Errorf("altitude = %#v, want 35100", got)
	}
	if got := m[ACARSProcessorPrefix+"AircraftBarometerAltitudeFeet"]; got != int64(35000) {
		t.Errorf("barometer altitude = %#v, want 35000", got)
	}
}

func TestOutboundID(t *testing.T) {
	for in, want := range map[string]string{
		"N00001":    "N00001",
		" .N00001 ": "N00001",
		"G-ABCD":    "G-ABCD",
		"":          "",
		"..":        "",
		"~abc123":   "",
		" .~abc123": "",
	} {
		if got := outboundID(in); got != want {
			t.Errorf("outboundID(%q) = %q, want %q", in, got, want)
		}
	}
}

// The tail code comes from the radio: it stays one path segment, and an
// address that is not a real ICAO one is not sent at all.
func TestADSBExchangeTailInURL(t *testing.T) {
	for tail, want := range map[string][]string{
		"A/B?c=1": {"/v2/registration/A%2FB%3Fc=1/"},
		"..":      nil,
		"~abc123": nil,
	} {
		f := serveJSON(t, `{}`)
		var asked []string
		respond := f.respond
		f.respond = func(w http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.URL.EscapedPath())
			respond(w, r)
		}
		pointADSBAt(t, f)
		m := APMessage{ACARSProcessorPrefix + "TailCode": tail}
		if _, err := (ADSBExchangeAnnotator{APIKey: "made-up"}).Annotate(newStore(), m); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(asked, want) {
			t.Errorf("%q: asked for %q, want %q", tail, asked, want)
		}
	}
}

// A tail code of punctuation only is not the registration of an aircraft that
// has none.
func TestTar1090PunctuationTailMatchesNothing(t *testing.T) {
	f := serveJSON(t, `{"aircraft":[{"hex":"abc123","squawk":"1200"}]}`)
	m, err := Tar1090Annotator{URL: f.URL}.Annotate(newStore(), APMessage{ACARSProcessorPrefix + "TailCode": "-"})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := m["Tar1090Annotator.Squawk"]; ok {
		t.Errorf("matched an aircraft without a registration, squawk %v", got)
	}
}

// tar1090 is matched by ICAO address first, which needs no registration, then
// by registration.
func TestTar1090MatchesByICAOAddress(t *testing.T) {
	f := serveJSON(t, `{"aircraft":[{"r":"N00001","hex":"def002","squawk":"1111"},{"hex":"abc001","squawk":"2222"}]}`)
	for name, tc := range map[string]struct {
		tail, icao string
		want       any
	}{
		"address over registration": {"N00001", "ABC001", "2222"},
		"address alone":             {"", "ABC001", "2222"},
		"unknown address":           {"N00001", "AAAAAA", "1111"},
		"neither":                   {"", "AAAAAA", nil},
	} {
		m, err := Tar1090Annotator{URL: f.URL}.Annotate(newStore(), APMessage{
			ACARSProcessorPrefix + "TailCode": tc.tail,
			ACARSProcessorPrefix + "ICAO":     tc.icao,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := m["Tar1090Annotator.Squawk"]; got != tc.want {
			t.Errorf("%s: squawk %v, want %v", name, got, tc.want)
		}
	}
}

// annotate runs an annotator against a service that knows the aircraft and
// returns only what the annotator added.
func annotate(t *testing.T, a Annotator, body string) APMessage {
	t.Helper()
	f := serveJSON(t, body)
	pointADSBAt(t, f)
	if tar1090, ok := a.(Tar1090Annotator); ok {
		tar1090.URL = f.URL
		a = tar1090
	}
	m, err := a.Annotate(newStore(), receivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	for key := range receivedMessage() {
		delete(m, key)
	}
	return m
}

const fullAircraft = `{"r":"N00001","hex":"ABC123","lat":35.1,"lon":-80.1,"alt_baro":1000,"gs":250,"nic":8,"rc":186,"squawk":"1200","nav_modes":["autopilot","vnav"],"mlat":["lat","lon"],"tisb":["x"]}`

// SelectedFields copied from the default list keeps every field.
func TestDefaultFieldsMatchEmittedKeys(t *testing.T) {
	useConfig(t, Config{})
	for name, tc := range map[string]struct {
		build func(selected []string) Annotator
		body  string
	}{
		"tar1090": {func(s []string) Annotator {
			return Tar1090Annotator{ReferenceGeolocation: "35,-80", SelectedFields: s}
		}, `{"aircraft":[` + fullAircraft + `]}`},
		"adsb": {func(s []string) Annotator {
			return ADSBExchangeAnnotator{APIKey: "made-up", ReferenceGeolocation: "35,-80", SelectedFields: s}
		}, `{"now":1750000000000,"ac":[` + fullAircraft + `]}`},
	} {
		all := annotate(t, tc.build(nil), tc.body)
		kept := annotate(t, tc.build(tc.build(nil).GetDefaultFields()), tc.body)
		for key := range withoutOldNames(all) {
			if _, ok := kept[key]; !ok {
				t.Errorf("%s: %s is not in the default fields", name, key)
			}
		}
		only := ACARSProcessorPrefix + "AircraftLatitude"
		if got := annotate(t, tc.build([]string{only}), tc.body); len(got) != 1 || got[only] == nil {
			t.Errorf("%s: selecting %s gave %v", name, only, got)
		}
	}
}

// Both services pad the callsign to eight characters.
func TestCallsignIsTrimmed(t *testing.T) {
	useConfig(t, Config{})
	body := `{"r":"N00001","flight":"XXA12   "}`
	tar := annotate(t, Tar1090Annotator{}, `{"aircraft":[`+body+`]}`)
	// The old name is carried for one release.
	for _, name := range []string{"Tar1090Annotator.Callsign", "Tar1090Annotator.AircraftTailCode"} {
		if tar[name] != "XXA12" {
			t.Errorf("%s = %q, want XXA12", name, tar[name])
		}
	}
	adsb := annotate(t, ADSBExchangeAnnotator{APIKey: "made-up"}, `{"ac":[`+body+`]}`)
	if got := adsb["ADSBExchangeAnnotator.Aircraft.[0].FlightNumber"]; got != "XXA12" {
		t.Errorf("ADS-B Exchange callsign = %q, want XXA12", got)
	}
}

// A degree of longitude on the equator is 111.319 km on the WGS84 ellipsoid,
// and a degree of latitude from it 110.574 km.
func TestTar1090Distance(t *testing.T) {
	useConfig(t, Config{})
	p := ACARSProcessorPrefix
	for name, tc := range map[string]struct {
		lat, lon, km float64
	}{
		"east":  {0, 1, 111.319},
		"west":  {0, -1, 111.319},
		"north": {1, 0, 110.574},
		"south": {-1, 0, 110.574},
	} {
		body := fmt.Sprintf(`{"aircraft":[{"r":"N00001","lat":%v,"lon":%v}]}`, tc.lat, tc.lon)
		got := annotate(t, Tar1090Annotator{ReferenceGeolocation: "0,0"}, body)
		for field, want := range map[string]float64{
			"AircraftDistanceKm": tc.km,
			"AircraftDistanceMi": tc.km / 1.609344,
			"AircraftDistanceNm": tc.km / 1.852,
		} {
			if value, _ := got[p+field].(float64); math.Abs(value-want) > 0.05 {
				t.Errorf("%s: %s = %v, want %.3f", name, field, got[p+field], want)
			}
		}
	}
}
