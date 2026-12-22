package app_test

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// What a lookup says names the aircraft or the flight is hidden in the text a
// public receiver gets, whether or not it is selected or added to the message.
// Everything here is made up.
func TestRedactHidesWhatLookupsReturn(t *testing.T) {
	airframes := func(t *testing.T, routeStatus int) annotators.AnnotateStep {
		f := testutil.NewFakeServer(t)
		f.Respond = func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/airframes/icao/A1B2C3", "/v1/airframes/tail/DQZZZ":
				_, _ = io.WriteString(w, `{"icao":"A1B2C3","tail":"DQYYY","icaoType":"C680"}`)
			case "/v1/messages":
				w.WriteHeader(routeStatus)
				_, _ = io.WriteString(w, `[
					{"flight":{"flight":"DLH8WK","flightIata":"AA42"}},
					{"flight":{"flight":"SWA6TR","flightIcao":"BAW7QK","flightIata":"AA42","departingAirport":"KJFK","destinationAirport":"KMIA"}}]`)
			}
		}
		return annotators.AnnotateStep{Airframes: annotators.AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL,
			SelectedFields: []string{"AirframesAnnotator.TypeCode"}}}
	}
	airframesReplies := func(t *testing.T, messages string) annotators.AnnotateStep {
		f := testutil.NewFakeServer(t)
		f.Respond = func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/messages" {
				_, _ = io.WriteString(w, messages)
			}
		}
		return annotators.AnnotateStep{Airframes: annotators.AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL}}
	}
	adsb := func(t *testing.T, body string) string {
		f := testutil.NewFakeServer(t)
		f.Respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }
		return f.URL
	}
	for name, c := range map[string]struct {
		message core.ACARSMessage
		step    func(*testing.T) annotators.AnnotateStep
		text    string
		secrets []string
	}{
		"Airframes flight and its forms": {
			core.ACARSMessage{ICAO: "A1B2C3", FlightNumber: "AA0042"},
			func(t *testing.T) annotators.AnnotateStep { return airframes(t, http.StatusOK) },
			"NOW SWA 6TR OR BAW 7QK WAS DLH 8WK SHIP DQYYY OK", []string{"6TR", "7QK", "8WK", "DQYYY"},
		},
		"Airframes address of a tail code": {
			core.ACARSMessage{AircraftTailCode: "DQZZZ"},
			func(t *testing.T) annotators.AnnotateStep { return airframes(t, http.StatusOK) },
			"CODE A1B2C3 SHIP DQYYY OK", []string{"A1B2C3", "DQYYY"},
		},
		"Airframes with a failed route": {
			core.ACARSMessage{AircraftTailCode: "DQZZZ", FlightNumber: "AA0042"},
			func(t *testing.T) annotators.AnnotateStep { return airframes(t, http.StatusInternalServerError) },
			"CODE A1B2C3 SHIP DQYYY OK", []string{"A1B2C3", "DQYYY"},
		},
		"tar1090 address": {
			core.ACARSMessage{AircraftTailCode: "DQZZZ"},
			func(t *testing.T) annotators.AnnotateStep {
				return annotators.AnnotateStep{Tar1090: annotators.Tar1090Annotator{
					URL:            adsb(t, `{"aircraft":[{"hex":"a1b2c3","r":"DQZZZ"}]}`),
					SelectedFields: []string{"Tar1090Annotator.Squawk"},
				}}
			},
			"CODE A1B2C3 OK", []string{"A1B2C3"},
		},
		"a provider passed over": {
			core.ACARSMessage{ICAO: "A1B2C3"},
			func(t *testing.T) annotators.AnnotateStep {
				return annotators.AnnotateStep{ADSBProviders: annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{
					{Name: annotators.ProviderTar1090, URL: adsb(t, `{"aircraft":[{"hex":"a1b2c3","r":"DQYYY","flight":"BAW7QK "}]}`)},
					{Name: annotators.ProviderTar1090, URL: adsb(t, `{"aircraft":[{"hex":"a1b2c3","lat":1,"lon":1}]}`)},
				}}}
			},
			"SHIP DQYYY AS BAW 7QK OK", []string{"DQYYY", "7QK"},
		},
		"Airframes flight that does not match": {
			core.ACARSMessage{ICAO: "A1B2C3", FlightNumber: "AA0042"},
			func(t *testing.T) annotators.AnnotateStep {
				return airframesReplies(t, `[{"flight":{"flight":"SWA6TR"}},{"flight":{"flight":"AA42","origin":1}}]`)
			},
			"WAS SWA 6TR OK", []string{"6TR"},
		},
		"Airframes flights partly decoded": {
			core.ACARSMessage{ICAO: "A1B2C3", FlightNumber: "AA0042"},
			func(t *testing.T) annotators.AnnotateStep {
				return airframesReplies(t, `[{"flight":{"flight":"SWA6TR","flightIata":7}}]`)
			},
			"WAS SWA 6TR OK", []string{"6TR"},
		},
		"ADS-B Exchange partly decoded": {
			core.ACARSMessage{ICAO: "A1B2C3"},
			func(t *testing.T) annotators.AnnotateStep {
				old := annotators.Adsbapiv2
				annotators.Adsbapiv2 = adsb(t, `{"ac":[{"hex":"a1b2c3","r":"DQYYY","flight":"BAW7QK ","t":5}]}`) + "/v2/%s"
				t.Cleanup(func() { annotators.Adsbapiv2 = old })
				return annotators.AnnotateStep{ADSB: annotators.ADSBExchangeAnnotator{APIKey: "made-up"}}
			},
			"SHIP DQYYY AS BAW 7QK OK", []string{"DQYYY", "7QK"},
		},
		"tar1090 entry partly decoded": {
			core.ACARSMessage{ICAO: "A1B2C3"},
			func(t *testing.T) annotators.AnnotateStep {
				return annotators.AnnotateStep{Tar1090: annotators.Tar1090Annotator{URL: adsb(t,
					`{"aircraft":[{"hex":"a1b2c3","r":"DQYYY","flight":"BAW7QK","t":5},{"hex":"d4e5f6","r":"DQXXX","t":5}]}`)}}
			},
			"SHIP DQYYY AS BAW 7QK OK", []string{"DQYYY", "7QK"},
		},
		"provider entry partly decoded": {
			core.ACARSMessage{AircraftTailCode: "DQZZZ"},
			func(t *testing.T) annotators.AnnotateStep {
				return annotators.AnnotateStep{ADSBProviders: annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{
					{Name: annotators.ProviderTar1090, URL: adsb(t, `{"aircraft":[{"hex":"a1b2c3","r":"DQZZZ","t":5}]}`)},
				}}}
			},
			"CODE A1B2C3 OK", []string{"A1B2C3"},
		},
		"watchlist row": {
			core.ACARSMessage{ICAO: "A1B2C3"},
			func(t *testing.T) annotators.AnnotateStep {
				list := filepath.Join(t.TempDir(), "list.csv")
				if err := os.WriteFile(list, []byte("ICAO,Registration\nA1B2C3,DQYYY\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return annotators.AnnotateStep{Watchlist: annotators.WatchlistAnnotator{Path: list}}
			},
			"SHIP DQYYY OK", []string{"DQYYY"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.UseConfig(t, config.Config{})
			m := c.message
			m.MessageText = c.text
			sent := testutil.SentText(t, &m, receivers.RedactStep{Enabled: true}, config.ProcessingStep{Annotate: c.step(t)})
			testutil.AssertHidden(t, c.text, sent, c.secrets...)
		})
	}
}
