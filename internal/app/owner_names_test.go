package app_test

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// With HideOwnerNamesFromPublic, an owner or operator name that a lookup
// returns reaches no public receiver, in the text or in a field, selected or
// not. Without it, and to a private receiver, it is sent as it is. Everything
// here is made up.
func TestOwnerNamesFromPublic(t *testing.T) {
	serve := func(t *testing.T, replies map[string]string) string {
		f := testutil.NewFakeServer(t)
		f.Respond = func(w http.ResponseWriter, r *http.Request) {
			for path, body := range replies {
				if strings.Contains(r.URL.Path, path) {
					_, _ = io.WriteString(w, body)
					return
				}
			}
		}
		return f.URL
	}
	airframes := func(selected ...string) func(*testing.T) annotators.AnnotateStep {
		return func(t *testing.T) annotators.AnnotateStep {
			return annotators.AnnotateStep{Airframes: annotators.AirframesAnnotator{Enabled: true, APIKey: "made-up",
				URL: serve(t, map[string]string{
					"/v1/airframes/": `{"icao":"A1B2C3","icaoType":"C680","airline":{"name":"Zebulon Quarry Holdings LLC"}}`,
					"/v1/messages":   `[{"flight":{"flight":"AA42","airline":{"name":"Vantablack Cargo"}}}]`,
				}),
				SelectedFields: selected}}
		}
	}
	tar1090 := func(selected ...string) func(*testing.T) annotators.AnnotateStep {
		return func(t *testing.T) annotators.AnnotateStep {
			return annotators.AnnotateStep{Tar1090: annotators.Tar1090Annotator{
				URL:            serve(t, map[string]string{"": `{"aircraft":[{"hex":"a1b2c3","ownOp":"Zebulon Quarry Holdings LLC"}]}`}),
				SelectedFields: selected,
			}}
		}
	}
	for name, c := range map[string]struct {
		step  func(*testing.T) annotators.AnnotateStep
		text  string
		names []string
	}{
		"Airframes": {airframes(), "FOR ZEBULON QUARRY HOLDINGS AND VANTABLACK  CARGO OK", []string{"Zebulon", "Vantablack"}},
		"Airframes, not selected": {
			airframes("AirframesAnnotator.TypeCode"), "FOR ZEBULON QUARRY HOLDINGS LLC OK", []string{"Zebulon"},
		},
		"tar1090":               {tar1090(), "FOR ZEBULON-QUARRY HOLDINGS, OK", []string{"Zebulon"}},
		"tar1090, not selected": {tar1090("Tar1090Annotator.Squawk"), "FOR ZEBULON QUARRY HOLDINGS OK", []string{"Zebulon"}},
		"a provider passed over": {
			func(t *testing.T) annotators.AnnotateStep {
				provider := func(body string) annotators.ADSBProvider {
					return annotators.ADSBProvider{Name: annotators.ProviderTar1090, URL: serve(t, map[string]string{"": body})}
				}
				return annotators.AnnotateStep{ADSBProviders: annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{
					provider(`{"aircraft":[{"hex":"a1b2c3","ownOp":"Vantablack Cargo"}]}`),
					provider(`{"aircraft":[{"hex":"a1b2c3","lat":1,"lon":1,"ownOp":"Zebulon Quarry Holdings LLC"}]}`),
				}}}
			},
			"FOR VANTABLACK CARGO AND ZEBULON QUARRY HOLDINGS OK", []string{"Zebulon", "Vantablack"},
		},
		"adsbdb": {
			func(t *testing.T) annotators.AnnotateStep {
				return annotators.AnnotateStep{ADSBdb: annotators.ADSBdbAnnotator{Enabled: true, URL: serve(t, map[string]string{
					"/aircraft/": `{"response":{"aircraft":{"registered_owner":"Zebulon Quarry Holdings LLC"}}}`,
					"/callsign/": `{"response":{"flightroute":{"airline":{"name":"Vantablack Cargo"}}}}`,
				})}}
			},
			"FOR ZEBULON QUARRY HOLDINGS AND VANTABLACK CARGO OK", []string{"Zebulon", "Vantablack"},
		},
		"watchlist": {
			func(t *testing.T) annotators.AnnotateStep {
				list := filepath.Join(t.TempDir(), "list.csv")
				if err := os.WriteFile(list, []byte("ICAO,Operator,#Tag 1,$Tag 2,$#Tag 3,#Link\nA1B2C3,Zebulon Quarry Holdings LLC,Zebulon's Toy,Zebulonair,Quarry Zebulon,https://example.invalid/zebulon\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return annotators.AnnotateStep{Watchlist: annotators.WatchlistAnnotator{Path: list}}
			},
			"FOR ZEBULON QUARRY HOLDINGS OK", []string{"Zebulon"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, mode := range []struct{ hide, redact bool }{{false, false}, {false, true}, {true, false}, {true, true}} {
				var c2 config.Config
				c2.ACARSProcessorSettings.HideOwnerNamesFromPublic = mode.hide
				testutil.UseConfig(t, c2)
				public, private := testutil.NewFakeServer(t), testutil.NewFakeServer(t)
				webhook := func(url string, isPublic bool) receivers.ReceiverStep {
					return receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{
						PublicPosting: core.PublicPosting{Public: isPublic, AllowUnredactedPublic: isPublic && !mode.redact},
						URL:           url, Method: "POST",
						PayloadGoTemplate: `{{ range $k, $v := . }}{{ $k }}={{ $v }};{{ end }}`,
					}}
				}
				step := c.step(t)
				s := testutil.UnpacedStore(step.Airframes.URL, step.ADSBdb.URL)
				m := &core.ACARSMessage{ICAO: "A1B2C3", FlightNumber: "AA0042", MessageText: c.text}
				app.NewPipeline([]config.ProcessingStep{
					{Annotate: step},
					{Send: webhook(private.URL, false)},
					{Redact: receivers.RedactStep{Enabled: mode.redact}, Send: webhook(public.URL, true)},
				}, s).Process(core.APMessageQeueueItem{Message: m, APMessage: m.Prepare()})
				s.Close()
				sent := testutil.OnlyRequest(t, public).Body
				if mode.hide {
					testutil.AssertHidden(t, c.text, sent, c.names...)
				} else if upper := strings.ToUpper(sent); !strings.Contains(upper, strings.ToUpper(c.names[0])) {
					t.Errorf("%+v: the name is not shown: %q", mode, sent)
				}
				if got := testutil.OnlyRequest(t, private).Body; !strings.Contains(strings.ToUpper(got), strings.ToUpper(c.names[0])) {
					t.Errorf("%+v: the private receiver lost the name: %q", mode, got)
				}
			}
		})
	}
}

// Every field that holds an owner or operator is hidden, with what else repeats
// the name, and the message given to the send is left as it is.
func TestOwnerNameFieldsFromPublic(t *testing.T) {
	var c config.Config
	c.ACARSProcessorSettings.HideOwnerNamesFromPublic = true
	testutil.UseConfig(t, c)
	fields := []string{
		"AircraftDBAnnotator.Owner", "FAAAnnotator.Owner", "WatchlistAnnotator.Operator",
		"Tar1090Annotator.AircraftOwnerOperator", "ADSBProvidersAnnotator.AircraftOwnerOperator",
		"ADSBdbAnnotator.Aircraft.RegisteredOwner", "AirframesAnnotator.Airline", "AirlineAnnotator.AirlineName",
	}
	for _, field := range fields {
		f := testutil.NewFakeServer(t)
		m := core.APMessage{field: "PERSON, MADEUP Q", "LLMAnnotator.Summary": "Flown by Person Madeup Q today",
			"FAAAnnotator.Model": "MADE UP 1"}
		s := core.NewStore()
		err := receivers.SendTo(s, &receivers.WebHookReceiver{
			PublicPosting: core.PublicPosting{Public: true, AllowUnredactedPublic: true}, URL: f.URL, Method: "POST",
			PayloadGoTemplate: `{{ range $k, $v := . }}{{ $v }};{{ end }}`,
		}, core.Delivery{Message: m})
		s.Close()
		if err != nil {
			t.Fatal(err)
		}
		sent := testutil.OnlyRequest(t, f).Body
		testutil.AssertHidden(t, field, sent, "Madeup")
		if !strings.Contains(sent, "MADE UP 1") || !strings.Contains(sent, receivers.Redacted) {
			t.Errorf("%s: %q", field, sent)
		}
		if m[field] != "PERSON, MADEUP Q" {
			t.Errorf("%s: the message was changed", field)
		}
	}
}
