package annotators_test

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestADSBExchangeHangUpIsAnError(t *testing.T) {
	f := testutil.NewFakeServer(t)
	f.Respond = func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	testutil.PointADSBAt(t, f)
	a := annotators.ADSBExchangeAnnotator{APIKey: "made-up"}
	if _, err := a.Annotate(core.NewStore(), testutil.ReceivedMessage()); err == nil {
		t.Error("no error when the server hangs up")
	}
}

func TestTar1090AircraftOnTheGround(t *testing.T) {
	f := testutil.ServeJSON(t, `{"aircraft":[{"r":"N00009","alt_baro":"ground"},{"r":"N-00001","alt_baro":"ground","squawk":"1200"}]}`)
	m, err := annotators.Tar1090Annotator{URL: f.URL}.Annotate(core.NewStore(), testutil.ReceivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	if got := m["Tar1090Annotator.Squawk"]; got != "1200" {
		t.Errorf("Squawk = %v, want 1200", got)
	}
	if got, ok := m[core.ACARSProcessorPrefix+"AircraftBarometerAltitudeFeet"]; ok {
		t.Errorf("altitude on the ground = %v, want none", got)
	}
}

func TestADSBExchangeAltitudeOnTheGround(t *testing.T) {
	testutil.PointADSBAt(t, testutil.ServeJSON(t, `{"ac":[{"r":"N00001","alt_baro":"ground","squawk":"1200"}]}`))
	m, err := annotators.ADSBExchangeAnnotator{APIKey: "made-up"}.Annotate(core.NewStore(), testutil.ReceivedMessage())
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
	f := testutil.ServeJSON(t, `{"aircraft":[`+aircraft+`]}`)
	tar, err := annotators.Tar1090Annotator{URL: f.URL}.Annotate(core.NewStore(), testutil.ReceivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	testutil.PointADSBAt(t, testutil.ServeJSON(t, `{"ac":[`+aircraft+`,{"r":"N00002","lat":1,"lon":2,"gs":3}]}`))
	adsb, err := annotators.ADSBExchangeAnnotator{APIKey: "made-up"}.Annotate(core.NewStore(), testutil.ReceivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	for name, m := range map[string]core.APMessage{"tar1090": tar, "adsb": adsb} {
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
func bothAnnotators(t *testing.T, tarBody, adsbBody, reference string) map[string]core.APMessage {
	t.Helper()
	testutil.PointADSBAt(t, testutil.ServeJSON(t, adsbBody))
	f := testutil.ServeJSON(t, tarBody)
	tar, err := annotators.Tar1090Annotator{URL: f.URL, ReferenceGeolocation: reference}.Annotate(core.NewStore(), testutil.ReceivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	adsb, err := annotators.ADSBExchangeAnnotator{APIKey: "made-up", ReferenceGeolocation: reference}.Annotate(core.NewStore(), testutil.ReceivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	return map[string]core.APMessage{"tar1090": tar, "adsb": adsb}
}

const (
	oneDegreeNorth = `{"r":"N00001","lat":1,"lon":0}`
	distanceNm     = "ACARSProcessor.AircraftDistanceNm"
)

func TestAircraftDistanceInNauticalMiles(t *testing.T) {
	got := bothAnnotators(t, `{"aircraft":[`+oneDegreeNorth+`]}`, `{"ac":[`+oneDegreeNorth+`]}`, " 0.0, 0.0 ")
	for name, m := range got {
		nm, _ := m[distanceNm].(float64)
		km, _ := m[core.ACARSProcessorPrefix+"AircraftDistanceKm"].(float64)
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
		earlier := testutil.ReceivedMessage()
		earlier[core.ACARSProcessorPrefix+"AircraftLatitude"] = 12.0
		f := testutil.ServeJSON(t, `{"aircraft":[`+entry+`]}`)
		m, err := annotators.Tar1090Annotator{URL: f.URL, ReferenceGeolocation: "1,1"}.Annotate(core.NewStore(), earlier)
		if err != nil {
			t.Fatal(err)
		}
		testutil.PointADSBAt(t, testutil.ServeJSON(t, `{"ac":[`+entry+`]}`))
		adsb, err := annotators.ADSBExchangeAnnotator{APIKey: "made-up", ReferenceGeolocation: "1,1"}.Annotate(core.NewStore(), testutil.ReceivedMessage())
		if err != nil {
			t.Fatal(err)
		}
		if m[core.ACARSProcessorPrefix+"AircraftLatitude"] != 12.0 {
			t.Errorf("tar1090, %s: latitude = %v", name, m[core.ACARSProcessorPrefix+"AircraftLatitude"])
		}
		for _, got := range []core.APMessage{m, adsb} {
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
		f := testutil.ServeJSON(t, `{"aircraft":[`+oneDegreeNorth+`]}`)
		m, err := annotators.Tar1090Annotator{URL: f.URL, ReferenceGeolocation: reference}.Annotate(core.NewStore(), testutil.ReceivedMessage())
		if (err == nil) != (reference == "") {
			t.Errorf("%q: error = %v", reference, err)
		}
		if _, ok := m[distanceNm]; ok {
			t.Errorf("%q: distance = %v, want none", reference, m[distanceNm])
		}
		if m[core.ACARSProcessorPrefix+"AircraftLatitude"] != 1.0 {
			t.Errorf("%q: the position is missing", reference)
		}
	}
}

func TestTar1090LastPosition(t *testing.T) {
	f := testutil.ServeJSON(t, `{"aircraft":[{"r":"N00001","lastPosition":{"lat":1,"lon":2,"seen_pos":90}}]}`)
	m, err := annotators.Tar1090Annotator{URL: f.URL}.Annotate(core.NewStore(), testutil.ReceivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	if m[core.ACARSProcessorPrefix+"AircraftLatitude"] != 1.0 || m["Tar1090Annotator.SeenPosition"] != 90.0 {
		t.Errorf("latitude %v, age %v", m[core.ACARSProcessorPrefix+"AircraftLatitude"], m["Tar1090Annotator.SeenPosition"])
	}
}

// tar1090 keeps the last position for 14 days. An old one is not where the
// aircraft is, and does not replace what an earlier annotator found.
func TestTar1090OldLastPosition(t *testing.T) {
	for age, taken := range map[string]bool{`"seen_pos":300`: true, `"seen_pos":301`: false, `"seen_pos":1000000`: false, `"nic":8`: false} {
		f := testutil.ServeJSON(t, `{"aircraft":[{"r":"N00001","flight":"XX0001","lastPosition":{"lat":1,"lon":2,`+age+`}}]}`)
		m := testutil.ReceivedMessage()
		m[core.ACARSProcessorPrefix+"AircraftLatitude"], m[core.ACARSProcessorPrefix+"AircraftLongitude"] = 40.0, -74.0
		m, err := annotators.Tar1090Annotator{URL: f.URL, ReferenceGeolocation: "40,-74"}.Annotate(core.NewStore(), m)
		if err != nil {
			t.Fatal(err)
		}
		_, distance := m[distanceNm]
		if got := m[core.ACARSProcessorPrefix+"AircraftLatitude"] == 1.0; got != taken || distance != taken {
			t.Errorf("%s: taken %t, distance %t, want %t", age, got, distance, taken)
		}
		if m["Tar1090Annotator.Callsign"] != "XX0001" {
			t.Errorf("%s: the rest of the aircraft is gone: %v", age, m)
		}
	}
}

func TestTar1090URL(t *testing.T) {
	for _, suffix := range []string{"", "/", "/tar1090/"} {
		f := testutil.ServeJSON(t, `{}`)
		if _, err := (annotators.Tar1090Annotator{URL: f.URL + suffix}).Annotate(core.NewStore(), testutil.ReceivedMessage()); err != nil {
			t.Fatal(err)
		}
		want := strings.TrimSuffix(suffix, "/") + "/data/aircraft.json"
		if got := testutil.OnlyRequest(t, f); got.Path != want {
			t.Errorf("%q: asked for %q, want %q", suffix, got.Path, want)
		}
	}
}

// alt_geom is the altitude; nic_baro is an integrity flag.
func TestADSBExchangeAltitude(t *testing.T) {
	testutil.PointADSBAt(t, testutil.ServeJSON(t, `{"ac":[{"r":"N00001","alt_geom":35100,"alt_baro":35000,"nic_baro":1}]}`))
	m, err := annotators.ADSBExchangeAnnotator{APIKey: "made-up"}.Annotate(core.NewStore(), testutil.ReceivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	if got := m[core.ACARSProcessorPrefix+"AircraftAltitudeFeet"]; got != 35100.0 {
		t.Errorf("altitude = %#v, want 35100", got)
	}
	if got := m[core.ACARSProcessorPrefix+"AircraftBarometerAltitudeFeet"]; got != int64(35000) {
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
		if got := core.OutboundID(in); got != want {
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
		f := testutil.ServeJSON(t, `{}`)
		var asked []string
		respond := f.Respond
		f.Respond = func(w http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.URL.EscapedPath())
			respond(w, r)
		}
		testutil.PointADSBAt(t, f)
		m := core.APMessage{core.ACARSProcessorPrefix + "TailCode": tail}
		if _, err := (annotators.ADSBExchangeAnnotator{APIKey: "made-up"}).Annotate(core.NewStore(), m); err != nil {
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
	f := testutil.ServeJSON(t, `{"aircraft":[{"hex":"abc123","squawk":"1200"}]}`)
	m, err := annotators.Tar1090Annotator{URL: f.URL}.Annotate(core.NewStore(), core.APMessage{core.ACARSProcessorPrefix + "TailCode": "-"})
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
	f := testutil.ServeJSON(t, `{"aircraft":[{"r":"N00001","hex":"def002","squawk":"1111"},{"hex":"abc001","squawk":"2222"}]}`)
	for name, tc := range map[string]struct {
		tail, icao string
		want       any
	}{
		"address over registration": {"N00001", "ABC001", "2222"},
		"address alone":             {"", "ABC001", "2222"},
		"unknown address":           {"N00001", "AAAAAA", "1111"},
		"neither":                   {"", "AAAAAA", nil},
	} {
		m, err := annotators.Tar1090Annotator{URL: f.URL}.Annotate(core.NewStore(), core.APMessage{
			core.ACARSProcessorPrefix + "TailCode": tc.tail,
			core.ACARSProcessorPrefix + "ICAO":     tc.icao,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := m["Tar1090Annotator.Squawk"]; got != tc.want {
			t.Errorf("%s: squawk %v, want %v", name, got, tc.want)
		}
	}
}

const fullAircraft = `{"r":"N00001","hex":"ABC123","lat":35.1,"lon":-80.1,"alt_baro":1000,"gs":250,"nic":8,"rc":186,"squawk":"1200","nav_modes":["autopilot","vnav"],"mlat":["lat","lon"],"tisb":["x"]}`

// SelectedFields copied from the default list keeps every field.
func TestDefaultFieldsMatchEmittedKeys(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for name, tc := range map[string]struct {
		build func(selected []string) core.Annotator
		body  string
	}{
		"tar1090": {func(s []string) core.Annotator {
			return annotators.Tar1090Annotator{ReferenceGeolocation: "35,-80", SelectedFields: s}
		}, `{"aircraft":[` + fullAircraft + `]}`},
		"adsb": {func(s []string) core.Annotator {
			return annotators.ADSBExchangeAnnotator{APIKey: "made-up", ReferenceGeolocation: "35,-80", SelectedFields: s}
		}, `{"now":1750000000000,"ac":[` + fullAircraft + `]}`},
	} {
		all := testutil.Annotate(t, tc.build(nil), tc.body)
		kept := testutil.Annotate(t, tc.build(tc.build(nil).GetDefaultFields()), tc.body)
		for key := range core.WithoutOldNames(all) {
			if _, ok := kept[key]; !ok {
				t.Errorf("%s: %s is not in the default fields", name, key)
			}
		}
		only := core.ACARSProcessorPrefix + "AircraftLatitude"
		if got := testutil.Annotate(t, tc.build([]string{only}), tc.body); len(got) != 1 || got[only] == nil {
			t.Errorf("%s: selecting %s gave %v", name, only, got)
		}
	}
}

// Both services pad the callsign to eight characters.
func TestCallsignIsTrimmed(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	body := `{"r":"N00001","flight":"XXA12   "}`
	tar := testutil.Annotate(t, annotators.Tar1090Annotator{}, `{"aircraft":[`+body+`]}`)
	// The old name is carried for one release.
	for _, name := range []string{"Tar1090Annotator.Callsign", "Tar1090Annotator.AircraftTailCode"} {
		if tar[name] != "XXA12" {
			t.Errorf("%s = %q, want XXA12", name, tar[name])
		}
	}
	adsb := testutil.Annotate(t, annotators.ADSBExchangeAnnotator{APIKey: "made-up"}, `{"ac":[`+body+`]}`)
	if got := adsb["ADSBExchangeAnnotator.Aircraft.[0].FlightNumber"]; got != "XXA12" {
		t.Errorf("ADS-B Exchange callsign = %q, want XXA12", got)
	}
}

// A degree of longitude on the equator is 111.319 km on the WGS84 ellipsoid,
// and a degree of latitude from it 110.574 km.
func TestTar1090Distance(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	p := core.ACARSProcessorPrefix
	for name, tc := range map[string]struct {
		lat, lon, km float64
	}{
		"east":  {0, 1, 111.319},
		"west":  {0, -1, 111.319},
		"north": {1, 0, 110.574},
		"south": {-1, 0, 110.574},
	} {
		body := fmt.Sprintf(`{"aircraft":[{"r":"N00001","lat":%v,"lon":%v}]}`, tc.lat, tc.lon)
		got := testutil.Annotate(t, annotators.Tar1090Annotator{ReferenceGeolocation: "0,0"}, body)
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
