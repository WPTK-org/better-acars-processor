package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// answers is a fake ADS-B service that answers every request the same way.
func answers(t *testing.T, status int, body string) *fakeServer {
	t.Helper()
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
	return f
}

func askedFor(f *fakeServer) (paths []string) {
	for _, r := range f.all() {
		paths = append(paths, r.Path)
	}
	return paths
}

const aircraftAt11 = `{"ac":[{"hex":"abc123","r":"N00001","flight":"DAL42 ","lat":1,"lon":1.5,"alt_baro":1000}]}`

func TestADSBProvidersInOrder(t *testing.T) {
	broken, unknown := answers(t, 500, ""), answers(t, 200, `{"ac":[]}`)
	knows, unused := answers(t, 200, aircraftAt11), answers(t, 200, aircraftAt11)
	a := ADSBProvidersAnnotator{ReferenceGeolocation: "1,1", Providers: []ADSBProvider{
		{Name: "adsb.lol", URL: broken.URL},
		{Name: "adsb.fi", URL: unknown.URL},
		{Name: "airplanes.live", URL: knows.URL},
		{Name: "tar1090", URL: unused.URL},
	}}
	m, err := a.Annotate(newStore(), receivedMessage())
	if err == nil || !strings.Contains(err.Error(), "adsb.lol") {
		t.Errorf("error = %v, want the failure of adsb.lol", err)
	}
	for field, want := range map[string]any{
		"ADSBProvidersAnnotator.Source":           "airplanes.live",
		"ADSBProvidersAnnotator.Credit":           "Data: airplanes.live https://airplanes.live",
		"ADSBProvidersAnnotator.Callsign":         "DAL42",
		ACARSProcessorPrefix + "AircraftLatitude": float64(1),
	} {
		if m[field] != want {
			t.Errorf("%s = %v, want %v", field, m[field], want)
		}
	}
	if d := GetAPMessageCommonFieldAsFloat64(m, "AircraftDistanceNm"); d < 29 || d > 31 {
		t.Errorf("distance = %v nautical miles, want about 30", d)
	}
	if got := askedFor(unknown); len(got) != 1 || got[0] != "/v2/registration/N00001" {
		t.Errorf("adsb.fi was asked for %q", got)
	}
	if got := askedFor(knows); len(got) != 1 || got[0] != "/v2/reg/N00001" {
		t.Errorf("airplanes.live was asked for %q", got)
	}
	if len(unused.all()) != 0 {
		t.Error("asked a provider after one found the aircraft")
	}
}

func TestADSBProvidersAddressAndKey(t *testing.T) {
	f := answers(t, 200, `{"ac":[]}`)
	a := ADSBProvidersAnnotator{Providers: []ADSBProvider{{Name: "adsb.lol", URL: f.URL, APIKey: "made-up"}}}
	m := receivedMessage()
	m[ACARSProcessorPrefix+"ICAO"] = "ABC123"
	if _, err := a.Annotate(newStore(), m); err != nil {
		t.Fatal(err)
	}
	requests := f.all()
	if len(requests) == 0 || requests[0].Path != "/v2/hex/ABC123" || requests[0].Header.Get("x-api-key") != "made-up" {
		t.Errorf("requests = %+v", requests)
	}
}

// A position is preferred to an aircraft that only was heard.
func TestADSBProvidersPreferAPosition(t *testing.T) {
	heard := answers(t, 200, `{"aircraft":[{"r":"N00001","squawk":"1200"}]}`)
	a := ADSBProvidersAnnotator{Providers: []ADSBProvider{
		{Name: "tar1090", URL: heard.URL},
		{Name: "adsb.fi", URL: answers(t, 200, aircraftAt11).URL},
	}}
	m, err := a.Annotate(newStore(), receivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	if m["ADSBProvidersAnnotator.Source"] != "adsb.fi" {
		t.Errorf("Source = %v", m["ADSBProvidersAnnotator.Source"])
	}
}

// After a 429 the provider is left alone for as long as it asked.
func TestADSBProvidersHonour429(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
	}
	a := ADSBProvidersAnnotator{Providers: []ADSBProvider{{Name: "adsb.lol", URL: f.URL}}}
	s := newStore()
	for i := range 3 {
		m := receivedMessage()
		m[ACARSProcessorPrefix+"TailCode"] = []string{"N1", "N2", "N3"}[i]
		_, _ = a.Annotate(s, m)
	}
	if got := len(f.all()); got != 1 {
		t.Errorf("%d requests, want 1", got)
	}
}

func TestLimiter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var slept []time.Duration
	l := &limiter{now: func() time.Time { return now }, sleep: func(d time.Duration) { slept = append(slept, d) }}
	take := func() error { return l.wait(time.Second, 3) }
	if err := take(); err != nil {
		t.Fatal(err)
	}
	// The next one waits its turn, the one after that would wait too long.
	if err := take(); err != nil || len(slept) != 2 || slept[1] != time.Second {
		t.Errorf("err = %v, slept %v", err, slept)
	}
	if err := take(); !errors.Is(err, errRateLimited) {
		t.Errorf("err = %v, want a skip", err)
	}
	now = now.Add(time.Minute)
	if err := take(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if err := take(); !errors.Is(err, errRateLimited) {
		t.Errorf("err = %v after the day's three", err)
	}
	now = now.Add(24 * time.Hour)
	if err := take(); err != nil {
		t.Errorf("the next day: %v", err)
	}
	l.block(time.Hour)
	now = now.Add(time.Minute)
	if err := take(); !errors.Is(err, errRateLimited) {
		t.Errorf("err = %v while blocked", err)
	}
}

func TestADSBProvidersSettings(t *testing.T) {
	for name, providers := range map[string][]ADSBProvider{
		"unknown name":        {{Name: "example"}},
		"tar1090 without URL": {{Name: "tar1090"}},
	} {
		info := ADSBProvidersAnnotator{Providers: providers}.info()
		if len(info.problems) == 0 {
			t.Errorf("%s: no problem reported", name)
		}
	}
	if (ADSBProvidersAnnotator{}).Configured() {
		t.Error("in use with no providers")
	}
}

// A base URL may hold a query, such as a key for a proxy.
func TestBaseURLWithAQuery(t *testing.T) {
	for name, tc := range map[string]struct {
		annotator func(url string) Annotator
		want      string
	}{
		"providers": {func(u string) Annotator {
			return ADSBProvidersAnnotator{Providers: []ADSBProvider{{Name: "adsb.fi", URL: u}}}
		}, "/base/v2/registration/N00001"},
		"adsbdb": {func(u string) Annotator { return ADSBdbAnnotator{Enabled: true, URL: u} }, "/base/v0/aircraft/N00001"},
	} {
		f := answers(t, 200, `{"ac":[],"response":{}}`)
		if _, err := tc.annotator(f.URL+"/base/?key=made-up").Annotate(newStore(), receivedMessage()); err != nil {
			t.Fatal(err)
		}
		r := f.all()
		if len(r) == 0 || r[0].Path != tc.want || r[0].Query != "key=made-up" {
			t.Errorf("%s: requests = %+v", name, r)
		}
	}
}

// A service that fails or hangs is left alone for a while, so that it does not
// hold up every message.
func TestBrokenServicesAreBackedOff(t *testing.T) {
	short := httpClient.Timeout
	t.Cleanup(func() { httpClient.Timeout = short })
	httpClient.Timeout = 200 * time.Millisecond
	for failure, respond := range map[string]func(http.ResponseWriter, *http.Request){
		"5xx":  func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) },
		"hung": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	} {
		for name, annotator := range map[string]func(url string) Annotator{
			"providers": func(u string) Annotator {
				return ADSBProvidersAnnotator{Providers: []ADSBProvider{{Name: "adsb.fi", URL: u}}}
			},
			"own tar1090 in the list": func(u string) Annotator {
				return ADSBProvidersAnnotator{Providers: []ADSBProvider{{Name: "tar1090", URL: u}}}
			},
			"tar1090": func(u string) Annotator { return Tar1090Annotator{URL: u} },
		} {
			f := newFakeServer(t)
			f.respond = respond
			a, s := annotator(f.URL), newStore()
			if _, err := a.Annotate(s, receivedMessage()); err == nil {
				t.Errorf("%s, %s: the first failure was not reported", name, failure)
			}
			if _, err := a.Annotate(s, receivedMessage()); err != nil {
				t.Errorf("%s, %s: skipping it is not an error: %v", name, failure, err)
			}
			if got := len(f.all()); got != 1 {
				t.Errorf("%s, %s: %d requests, want 1", name, failure, got)
			}
		}
	}
}

// Unknown aircraft stay unknown for minutes, and one known by its address is not
// asked about again by registration.
func TestUnknownAircraftCostOneRequest(t *testing.T) {
	f := answers(t, 200, `{"ac":[]}`)
	a := ADSBProvidersAnnotator{Providers: []ADSBProvider{{Name: "adsb.fi", URL: f.URL}}}
	s := newStore()
	cache := keep(s, replyKey{strings.TrimPrefix(f.URL, "http://")}, newTTLCache[[]byte])
	now := time.Now()
	cache.now = func() time.Time { return now }
	m := receivedMessage()
	m[ACARSProcessorPrefix+"ICAO"] = "ABC123"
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
	l := &limiter{now: func() time.Time { return now }}
	l.sleep = func(d time.Duration) {
		if d > 0 {
			l.block(time.Hour)
		}
	}
	if err := l.wait(time.Second, 0); err != nil {
		t.Fatal(err)
	}
	if err := l.wait(time.Second, 0); !errors.Is(err, errRateLimited) {
		t.Errorf("err = %v, want a skip", err)
	}
}

func TestLimiterWarnsOncePerBlock(t *testing.T) {
	logs := captureLogs(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := &limiter{name: "https://example.invalid", now: func() time.Time { return now }, sleep: func(time.Duration) {}}
	warned := func(want int, when string) {
		t.Helper()
		if got := strings.Count(logs.String(), "level=warn"); got != want {
			t.Errorf("%s: %d warnings, want %d:\n%s", when, got, want, logs.String())
		}
	}
	for range 4 {
		_ = l.wait(0, 1)
	}
	warned(1, "daily limit")
	now = now.Add(24 * time.Hour)
	for range 3 {
		_ = l.wait(0, 1)
	}
	warned(2, "the next day's limit")
	refused := &statusError{"GET", "example.invalid", http.StatusForbidden, 0}
	l.failed(refused)
	l.failed(refused)
	warned(3, "403")
	now = now.Add(time.Hour)
	l.failed(refused)
	warned(4, "403 again later")
}
