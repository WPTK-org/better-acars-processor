package annotators_test

import (
	"io"
	"net/http"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestWeather(t *testing.T) {
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Query().Get("ids") != "KJFK":
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/api/data/metar":
			_, _ = io.WriteString(w, `[{"rawOb":"METAR KJFK made up","fltCat":"VFR"}]`)
		case r.URL.Path == "/api/data/taf":
			_, _ = io.WriteString(w, `[{"rawTAF":"TAF KJFK made up"}]`)
		}
	}
	a, s := annotators.WeatherAnnotator{Enabled: true, TAF: true, URL: f.URL}, core.NewStore()
	to := func(code string) core.APMessage {
		return core.APMessage{core.ACARSProcessorPrefix + "DestinationAirport": code}
	}
	for range 2 {
		got, err := a.Annotate(s, to("kjfk"))
		if err != nil || got[a.Name()+".METAR"] != "METAR KJFK made up" || got[a.Name()+".TAF"] != "TAF KJFK made up" ||
			got[a.Name()+".FlightCategory"] != "VFR" || got[a.Name()+".Station"] != "KJFK" || got[a.Name()+".Source"] != "message" {
			t.Errorf("%v %v", got, err)
		}
	}
	// No data, kept too.
	s2 := core.NewStore()
	for range 2 {
		if got, err := a.Annotate(s2, to("ZZZZ")); err != nil || len(got) != 1 {
			t.Errorf("no data: %v %v", got, err)
		}
	}
	if n := len(f.All()); n != 4 {
		t.Errorf("%d requests, want 2 for each station", n)
	}
	if ua := f.All()[0].Header.Get("User-Agent"); ua != core.WebhookUserAgent {
		t.Errorf("user agent %q", ua)
	}
	// Nothing to ask about.
	for _, code := range []string{"", "JFK", "K1A2", "KJFK,EGLL"} {
		if got, _ := a.Annotate(s, to(code)); len(got) != 1 {
			t.Errorf("%q: %v", code, got)
		}
	}
}

func TestWeatherStation(t *testing.T) {
	s := core.NewStore()
	m := core.APMessage{"AirportsAnnotator.ICAO": "EGLL, KBOS"}
	if station, source := annotators.WeatherStation(s, m); station != "KBOS" || source != "message text" {
		t.Error(station, source)
	}
	m["ADSBdbAnnotator.Route.Destination.ICAOCode"] = "KMIA"
	if station, source := annotators.WeatherStation(s, m); station != "KMIA" || source != "ADSBdb route" {
		t.Error(station, source)
	}
	m[core.ACARSProcessorPrefix+"DestinationAirport"] = "KATL"
	if station, _ := annotators.WeatherStation(s, m); station != "KATL" {
		t.Error(station)
	}
}

// The destination of a looked-up route would tell a public reader the route.
func TestWeatherKeepsRoutesFromPublicReceivers(t *testing.T) {
	s := core.NewStore()
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{
		{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: "http://example.invalid", PublicPosting: core.PublicPosting{Public: true}}}},
	}})
	m := core.APMessage{"ADSBdbAnnotator.Route.Destination.ICAOCode": "KMIA"}
	if station, _ := annotators.WeatherStation(s, m); station != "" {
		t.Error("the route's destination was used:", station)
	}
	m["AirportsAnnotator.ICAO"] = "EGLL"
	if station, source := annotators.WeatherStation(s, m); station != "EGLL" || source != "message text" {
		t.Error(station, source)
	}
}

// From the text, the destination is wanted, and a route names the origin first.
func TestWeatherStationFromText(t *testing.T) {
	for _, tc := range []struct{ text, found, want string }{
		{"KJFK/KBOS", "KJFK, KBOS", "KBOS"},
		{"FPN/RP:DA:KJFK:AA:EGLL:CR:KJFKEGLL", "KJFK, EGLL", "EGLL"},
		{":AA:EGLL:DA:KJFK", "EGLL, KJFK", "EGLL"},
		{"DEST EGLL FROM KBOS", "EGLL, KBOS", "EGLL"},
		{"DESTINATION: EGLL KBOS", "EGLL, KBOS", "EGLL"},
		{"KJFK/KBOS ALTN KPVD", "KJFK, KBOS, KPVD", "KBOS"},
		{"WXR KJFK", "KJFK", "KJFK"},
		{"ORIG KJFK", "KJFK", ""},
		{"FPN:DA:KJFK", "KJFK", ""},
		// Which of three is the destination is anyone's guess.
		{"KJFK KBOS KPVD", "KJFK, KBOS, KPVD", ""},
	} {
		station, _ := annotators.WeatherStation(core.NewStore(), core.APMessage{"AirportsAnnotator.ICAO": tc.found, core.ACARSProcessorPrefix + "MessageText": tc.text})
		if station != tc.want {
			t.Errorf("%q: %q, want %q", tc.text, station, tc.want)
		}
	}
}

// Labels for both ends, and IATA codes, must not turn the origin into the
// destination. Run through the Airports annotator, as a message is.
func TestWeatherDestinationFromCombinedLabels(t *testing.T) {
	for _, tc := range []struct {
		text string
		iata bool
		want string
	}{
		{"ORIG/DEST KJFK/KBOS", false, "KBOS"},
		{"DEP/DEST KJFK/KBOS", false, "KBOS"},
		{"DEP-ARR: KJFK-KBOS", false, "KBOS"},
		{"DEST/ORIG KBOS/KJFK", false, "KBOS"},
		{"ORIG DEST\nKJFK KBOS", false, "KBOS"},
		{"ORIG DEST ALTN\r\nKJFK KBOS KPVD", false, "KBOS"},
		{"ORIG/DEST JFK/KBOS", true, "KBOS"},
		{"DEST BOS FROM KJFK", true, "KBOS"},
		{"FROM KJFK TO KBOS", false, "KBOS"},
		{"DEST ETA KBOS", false, "KBOS"},
		// The destination's alternate is one label.
		{"KJFK KBOS DEST ALTN KPVD", false, "KBOS"},
		{"KJFK KBOS DEST ALTERNATE KPVD", false, "KBOS"},
		{"DEST ALTN: KPVD", false, ""},
		{"DEST ALTERNATE KPVD", false, ""},
		{"DEST ALTN\nKBOS KPVD", false, ""},
		// Not to be told: no weather rather than the origin's.
		{"ORG/DEST KJFK/KBOS", false, ""},
		{"DEPT/DEST KJFK/KBOS", false, ""},
		{"ORG / DEST KJFK / KBOS", false, ""},
		{"ORG-DEST KJFK-KBOS", false, ""},
		{"TO/FROM KBOS/KJFK", false, ""},
		{"DEST/ORG KBOS/KJFK", false, ""},
		{"TO/ORIG KBOS/KJFK", false, ""},
		{"DEST BOS FROM KJFK", false, ""},
		{"DEST BOS KJFK", false, ""},
		{"ORIG/DEST JFK/BOS", true, ""},
		{"ORIG/DEST KJFK", false, ""},
		{"ORIG DEST ETA\nKJFK KBOS 1234", false, ""},
		{"FROM KJFK", false, ""},
	} {
		s := core.NewStore()
		m, err := annotators.AirportsAnnotator{Enabled: true, IATA: tc.iata}.Annotate(s, core.APMessage{core.ACARSProcessorPrefix + "MessageText": tc.text})
		if err != nil {
			t.Fatal(err)
		}
		if station, _ := annotators.WeatherStation(s, m); station != tc.want {
			t.Errorf("%q (IATA %t): %q, want %q", tc.text, tc.iata, station, tc.want)
		}
	}
}
