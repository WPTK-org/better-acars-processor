package annotators_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func askedFor(f *testutil.FakeServer) (paths []string) {
	for _, r := range f.All() {
		paths = append(paths, r.Path)
	}
	return paths
}

const aircraftAt11 = `{"ac":[{"hex":"abc123","r":"N00001","flight":"DAL42 ","lat":1,"lon":1.5,"alt_baro":1000}]}`

func TestADSBProvidersInOrder(t *testing.T) {
	broken, unknown := testutil.Answers(t, 500, ""), testutil.Answers(t, 200, `{"ac":[]}`)
	knows, unused := testutil.Answers(t, 200, aircraftAt11), testutil.Answers(t, 200, aircraftAt11)
	a := annotators.ADSBProvidersAnnotator{ReferenceGeolocation: "1,1", Providers: []annotators.ADSBProvider{
		{Name: "adsb.lol", URL: broken.URL},
		{Name: "adsb.fi", URL: unknown.URL},
		{Name: "airplanes.live", URL: knows.URL},
		{Name: "tar1090", URL: unused.URL},
	}}
	m, err := a.Annotate(core.NewStore(), testutil.ReceivedMessage())
	if err == nil || !strings.Contains(err.Error(), "adsb.lol") {
		t.Errorf("error = %v, want the failure of adsb.lol", err)
	}
	for field, want := range map[string]any{
		"ADSBProvidersAnnotator.Source":                "airplanes.live",
		"ADSBProvidersAnnotator.Credit":                "Data: airplanes.live https://airplanes.live",
		"ADSBProvidersAnnotator.Callsign":              "DAL42",
		core.ACARSProcessorPrefix + "AircraftLatitude": float64(1),
	} {
		if m[field] != want {
			t.Errorf("%s = %v, want %v", field, m[field], want)
		}
	}
	if d := core.GetAPMessageCommonFieldAsFloat64(m, "AircraftDistanceNm"); d < 29 || d > 31 {
		t.Errorf("distance = %v nautical miles, want about 30", d)
	}
	if got := askedFor(unknown); len(got) != 1 || got[0] != "/v2/registration/N00001" {
		t.Errorf("adsb.fi was asked for %q", got)
	}
	if got := askedFor(knows); len(got) != 1 || got[0] != "/v2/reg/N00001" {
		t.Errorf("airplanes.live was asked for %q", got)
	}
	if len(unused.All()) != 0 {
		t.Error("asked a provider after one found the aircraft")
	}
}

func TestADSBProvidersAddressAndKey(t *testing.T) {
	f := testutil.Answers(t, 200, `{"ac":[]}`)
	a := annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{{Name: "adsb.lol", URL: f.URL, APIKey: "made-up"}}}
	m := testutil.ReceivedMessage()
	m[core.ACARSProcessorPrefix+"ICAO"] = "ABC123"
	if _, err := a.Annotate(core.NewStore(), m); err != nil {
		t.Fatal(err)
	}
	requests := f.All()
	if len(requests) == 0 || requests[0].Path != "/v2/hex/ABC123" || requests[0].Header.Get("x-api-key") != "made-up" {
		t.Errorf("requests = %+v", requests)
	}
}

// A position is preferred to an aircraft that only was heard.
func TestADSBProvidersPreferAPosition(t *testing.T) {
	heard := testutil.Answers(t, 200, `{"aircraft":[{"r":"N00001","squawk":"1200"}]}`)
	a := annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{
		{Name: "tar1090", URL: heard.URL},
		{Name: "adsb.fi", URL: testutil.Answers(t, 200, aircraftAt11).URL},
	}}
	m, err := a.Annotate(core.NewStore(), testutil.ReceivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	if m["ADSBProvidersAnnotator.Source"] != "adsb.fi" {
		t.Errorf("Source = %v", m["ADSBProvidersAnnotator.Source"])
	}
}

// A provider that only knows where the aircraft was days ago does not keep the
// next from being asked.
func TestADSBProvidersPassAnOldPosition(t *testing.T) {
	old := testutil.ServeJSON(t, `{"aircraft":[{"r":"N00001","lastPosition":{"lat":10,"lon":20,"seen_pos":1000000}}]}`)
	fresh := testutil.Answers(t, 200, aircraftAt11)
	m, err := annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{
		{Name: annotators.ProviderTar1090, URL: old.URL}, {Name: "adsb.lol", URL: fresh.URL},
	}}.Annotate(core.NewStore(), testutil.ReceivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	if got := m[core.ACARSProcessorPrefix+"AircraftLatitude"]; got != 1.0 {
		t.Errorf("latitude %v, want 1 from the second provider", got)
	}
}

// After a 429 the provider is left alone for as long as it asked.
func TestADSBProvidersHonour429(t *testing.T) {
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
	}
	a := annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{{Name: "adsb.lol", URL: f.URL}}}
	s := core.NewStore()
	for i := range 3 {
		m := testutil.ReceivedMessage()
		m[core.ACARSProcessorPrefix+"TailCode"] = []string{"N1", "N2", "N3"}[i]
		_, _ = a.Annotate(s, m)
	}
	if got := len(f.All()); got != 1 {
		t.Errorf("%d requests, want 1", got)
	}
}

func TestLimiter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var slept []time.Duration
	l := &core.Limiter{Now: func() time.Time { return now }, Sleep: func(d time.Duration) { slept = append(slept, d) }}
	take := func() error { return l.Wait(time.Second, 3) }
	if err := take(); err != nil {
		t.Fatal(err)
	}
	// The next one waits its turn, the one after that would wait too long.
	if err := take(); err != nil || len(slept) != 2 || slept[1] != time.Second {
		t.Errorf("err = %v, slept %v", err, slept)
	}
	if err := take(); !errors.Is(err, core.ErrRateLimited) {
		t.Errorf("err = %v, want a skip", err)
	}
	now = now.Add(time.Minute)
	if err := take(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if err := take(); !errors.Is(err, core.ErrRateLimited) {
		t.Errorf("err = %v after the day's three", err)
	}
	now = now.Add(24 * time.Hour)
	if err := take(); err != nil {
		t.Errorf("the next day: %v", err)
	}
	l.Block(time.Hour)
	now = now.Add(time.Minute)
	if err := take(); !errors.Is(err, core.ErrRateLimited) {
		t.Errorf("err = %v while blocked", err)
	}
}

func TestADSBProvidersSettings(t *testing.T) {
	for name, providers := range map[string][]annotators.ADSBProvider{
		"unknown name":        {{Name: "example"}},
		"tar1090 without URL": {{Name: "tar1090"}},
	} {
		info := annotators.ADSBProvidersAnnotator{Providers: providers}.Info()
		if len(info.Problems) == 0 {
			t.Errorf("%s: no problem reported", name)
		}
	}
	if (annotators.ADSBProvidersAnnotator{}).Configured() {
		t.Error("in use with no providers")
	}
}

// A base URL may hold a query, such as a key for a proxy.
func TestBaseURLWithAQuery(t *testing.T) {
	for name, tc := range map[string]struct {
		annotator func(url string) core.Annotator
		want      string
	}{
		"providers": {func(u string) core.Annotator {
			return annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{{Name: "adsb.fi", URL: u}}}
		}, "/base/v2/registration/N00001"},
		"adsbdb": {func(u string) core.Annotator { return annotators.ADSBdbAnnotator{Enabled: true, URL: u} }, "/base/v0/aircraft/N00001"},
	} {
		f := testutil.Answers(t, 200, `{"ac":[],"response":{}}`)
		if _, err := tc.annotator(f.URL+"/base/?key=made-up").Annotate(core.NewStore(), testutil.ReceivedMessage()); err != nil {
			t.Fatal(err)
		}
		r := f.All()
		if len(r) == 0 || r[0].Path != tc.want || r[0].Query != "key=made-up" {
			t.Errorf("%s: requests = %+v", name, r)
		}
	}
}

// A service that fails or hangs is left alone for a while, so that it does not
// hold up every message, and asked again after that. The messages name different
// aircraft and airports, so no answer comes from what is kept.
func TestBrokenServicesAreBackedOff(t *testing.T) {
	exchange := annotators.Adsbapiv2
	t.Cleanup(func() { annotators.Adsbapiv2 = exchange })
	for failure, respond := range map[string]func(http.ResponseWriter, *http.Request){
		"429":  func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) },
		"401":  func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
		"5xx":  func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) },
		"hung": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	} {
		for name, annotator := range map[string]func(url string) core.Annotator{
			"providers": func(u string) core.Annotator {
				return annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{{Name: "adsb.fi", URL: u}}}
			},
			"own tar1090 in the list": func(u string) core.Annotator {
				return annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{{Name: "tar1090", URL: u}}}
			},
			"tar1090": func(u string) core.Annotator { return annotators.Tar1090Annotator{URL: u} },
			"ADS-B Exchange": func(u string) core.Annotator {
				annotators.Adsbapiv2 = u + "/v2/%s"
				return annotators.ADSBExchangeAnnotator{APIKey: "made-up"}
			},
			"adsbdb": func(u string) core.Annotator { return annotators.ADSBdbAnnotator{Enabled: true, URL: u} },
			"Airframes": func(u string) core.Annotator {
				return annotators.AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: u}
			},
			"weather": func(u string) core.Annotator { return annotators.WeatherAnnotator{Enabled: true, URL: u} },
		} {
			t.Run(name+", "+failure, func(t *testing.T) {
				testutil.Bubble(t, func(t *testing.T) {
					testutil.UseConfig(t, config.Config{})
					f := testutil.NewBubbleServer(t)
					f.Respond = respond
					a, s := annotator(f.URL), core.NewStore()
					defer s.Close()
					airports := []string{"KJFK", "KBOS", "KMIA", "KATL", "KORD"}
					ask := func(n int) error {
						_, err := a.Annotate(s, core.APMessage{
							core.ACARSProcessorPrefix + "TailCode":           fmt.Sprintf("N0000%d", n),
							core.ACARSProcessorPrefix + "DestinationAirport": airports[n],
						})
						return err
					}
					if err := ask(0); err == nil {
						t.Error("the first failure was not reported")
					}
					for n := 1; n < 4; n++ {
						if err := ask(n); err != nil {
							t.Errorf("skipping it is not an error: %v", err)
						}
					}
					if got := len(f.All()); got != 1 {
						t.Errorf("%d requests for 4 messages, want 1", got)
					}
					time.Sleep(24 * time.Hour)
					if err := ask(4); err == nil || len(f.All()) != 2 {
						t.Errorf("a day later: %v, %d requests in all, want 2", err, len(f.All()))
					}
				})
			})
		}
	}
}

// Unknown aircraft stay unknown for minutes, and one known by its address is not
// asked about again by registration.
func TestUnknownAircraftCostOneRequest(t *testing.T) {
	f := testutil.Answers(t, 200, `{"ac":[]}`)
	a := annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{{Name: "adsb.fi", URL: f.URL}}}
	s := core.NewStore()
	cache := core.Keep(s, core.ReplyKey{Host: strings.TrimPrefix(f.URL, "http://")}, core.NewTTLCache[[]byte])
	now := time.Now()
	cache.Now = func() time.Time { return now }
	m := testutil.ReceivedMessage()
	m[core.ACARSProcessorPrefix+"ICAO"] = "ABC123"
	for range 2 {
		if _, err := a.Annotate(s, m); err != nil {
			t.Fatal(err)
		}
		now = now.Add(4 * time.Minute)
	}
	if got := askedFor(f); len(got) != 1 || got[0] != "/v2/hex/ABC123" {
		t.Errorf("asked for %q", got)
	}
}

// A request that waited its turn is not made if the service meanwhile said to
// stay away.
func TestLimiterChecksTheBlockAfterWaiting(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := &core.Limiter{Now: func() time.Time { return now }}
	l.Sleep = func(d time.Duration) {
		if d > 0 {
			l.Block(time.Hour)
		}
	}
	if err := l.Wait(time.Second, 0); err != nil {
		t.Fatal(err)
	}
	if err := l.Wait(time.Second, 0); !errors.Is(err, core.ErrRateLimited) {
		t.Errorf("err = %v, want a skip", err)
	}
}

func TestLimiterWarnsOncePerBlock(t *testing.T) {
	logs := testutil.CaptureLogs(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := &core.Limiter{Name: "https://example.invalid", Now: func() time.Time { return now }, Sleep: func(time.Duration) {}}
	warned := func(want int, when string) {
		t.Helper()
		if got := strings.Count(logs.String(), "level=warn"); got != want {
			t.Errorf("%s: %d warnings, want %d:\n%s", when, got, want, logs.String())
		}
	}
	for range 4 {
		_ = l.Wait(0, 1)
	}
	warned(1, "daily limit")
	now = now.Add(24 * time.Hour)
	for range 3 {
		_ = l.Wait(0, 1)
	}
	warned(2, "the next day's limit")
	refused := &core.StatusError{Method: "GET", Host: "example.invalid", Code: http.StatusForbidden, RetryAfter: 0}
	l.Failed(refused)
	l.Failed(refused)
	warned(3, "403")
	now = now.Add(time.Hour)
	l.Failed(refused)
	warned(4, "403 again later")
}
