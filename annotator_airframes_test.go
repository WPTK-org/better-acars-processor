package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// airframesServer answers as the API does, about an invented aircraft.
func airframesServer(t *testing.T) *fakeServer {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("RateLimit-Policy", "minute;q=200;w=60, hour;q=5000;w=3600, day;q=50000;w=86400")
		w.Header().Set("RateLimit", "minute;a=199;w=60, hour;a=4999;w=1980, day;a=49949;w=41580")
		switch r.URL.Path {
		case "/v1/airframes/icao/ABC123", "/v1/airframes/tail/N00001":
			_, _ = io.WriteString(w, `{"icao":"ABC123","icaoType":"C680","manufacturer":"MADE UP WORKS","manufacturerModel":"JET 1","owner":"A MADE UP PERSON","airline":{"name":"Made Up Owner"}}`)
		case "/v1/messages":
			_, _ = io.WriteString(w, `[{"flight":null},
				{"flight":{"flight":"ZZ9","departingAirport":"KBOS","destinationAirport":"KSFO"}},
				{"flight":{"flight":"AAL42","flightIata":"AA42","departingAirport":"KJFK","destinationAirport":"KMIA","airline":{"name":"Made Up Air"}}}]`)
		}
	}
	return f
}

func airframesMessage(icao, tail, flight string) APMessage {
	m := refMessage(icao, tail)
	m[ACARSProcessorPrefix+"FlightNumber"] = flight
	return m
}

func TestAirframes(t *testing.T) {
	f := airframesServer(t)
	a := AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL}
	for _, m := range []APMessage{airframesMessage("ABC123", "", "AA0042"), airframesMessage("", "N00001", "AAL42")} {
		got, err := a.Annotate(newStore(), m)
		if err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]any{
			"TypeCode": "C680", "Model": "JET 1", "Airline": "Made Up Owner", "FlightAirline": "Made Up Air", "Flight": "AAL42",
			"Origin": "KJFK", "Destination": "KMIA", "Credit": airframesCredit,
		} {
			if got[a.Name()+"."+key] != want {
				t.Errorf("%s = %v, want %v", key, got[a.Name()+"."+key], want)
			}
		}
		for _, value := range got {
			if value == "A MADE UP PERSON" {
				t.Error("the owner came through")
			}
		}
	}
	if key := f.all()[0].Header.Get("X-API-Key"); key != "made-up" {
		t.Errorf("key %q", key)
	}
	// A flight that is not this message's has no route for it.
	got, _ := a.Annotate(newStore(), airframesMessage("ABC123", "", "UA1"))
	if _, ok := got[a.Name()+".Origin"]; ok {
		t.Errorf("another flight's route: %v", got)
	}
	// The credit stays with whatever is selected.
	a.SelectedFields = []string{a.Name() + ".TypeCode"}
	got, _ = a.Annotate(newStore(), airframesMessage("ABC123", "", ""))
	if got[a.Name()+".Credit"] != airframesCredit || got[a.Name()+".Model"] != nil {
		t.Error(got)
	}
}

func TestAirframesPacing(t *testing.T) {
	for name, tc := range map[string]struct {
		left           string
		interval, stop time.Duration
		ok             bool
	}{
		"plenty":   {"minute;a=199;w=60, hour;a=4999;w=1980, day;a=49949;w=41580", 300 * time.Millisecond, 0, true},
		"low":      {"minute;a=10;w=40, hour;a=4000;w=1980", 4 * time.Second, 0, true},
		"used up":  {"minute;a=199;w=60, hour;a=0;w=1200", 300 * time.Millisecond, 20 * time.Minute, true},
		"low day":  {"minute;a=199;w=60, day;a=100;w=1000", 10 * time.Second, 0, true},
		"no word":  {"", 0, 0, false},
		"nonsense": {"minute;a=x;w=y", 0, 0, false},
	} {
		h := http.Header{}
		h.Set("RateLimit-Policy", "minute;q=200;w=60, hour;q=5000;w=3600, day;q=50000;w=86400")
		h.Set("RateLimit", tc.left)
		interval, stop, ok := airframesWait(h)
		if interval != tc.interval || stop != tc.stop || ok != tc.ok {
			t.Errorf("%s: %v %v %v", name, interval, stop, ok)
		}
	}
}

// A limit reported as used up stops the requests until its window starts again.
func TestAirframesStopsAtTheLimit(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("RateLimit", "minute;a=0;w=30")
		_, _ = io.WriteString(w, `{}`)
	}
	a, s := AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL}, newStore()
	for _, icao := range []string{"000001", "000002"} {
		if _, err := a.Annotate(s, refMessage(icao, "")); err != nil {
			t.Error(err)
		}
	}
	if n := len(f.all()); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
}

// Nothing Airframes said reaches a public receiver unless that is allowed, and
// the route does not even then.
func TestAirframesIsNotRepostedPublicly(t *testing.T) {
	fields := []string{"TypeCode", "Flight", "FlightAirline", "Origin", "Destination"}
	for _, tc := range []struct {
		public, allow bool
		want          string
	}{
		{true, false, ""},
		{true, true, "TypeCode"},
		{false, false, "TypeCode Flight FlightAirline Origin Destination"},
		{false, true, "TypeCode Flight FlightAirline Origin Destination"},
	} {
		f := newFakeServer(t)
		useConfig(t, Config{Steps: []ProcessingStep{{Annotate: AnnotateStep{Airframes: AirframesAnnotator{
			Enabled: true, APIKey: "made-up", AllowPublicRepost: tc.allow,
		}}}}})
		payload := `{{ index . "ACARSProcessor.TailCode" }}`
		m := refMessage("ABC123", "N00001")
		for _, field := range fields {
			payload += ` {{ index . "AirframesAnnotator.` + field + `" }}`
			m["AirframesAnnotator."+field] = "value-of-" + field
		}
		send := ReceiverStep{Webhook: WebHookReceiver{
			PublicPosting: PublicPosting{Public: tc.public, AllowUnredactedPublic: true},
			URL:           f.URL, Method: http.MethodPost, PayloadGoTemplate: payload,
		}}
		if err := send.Send(newStore(), Delivery{Message: m, Step: 1}); err != nil {
			t.Fatal(err)
		}
		body := f.all()[0].Body
		var got []string
		for _, field := range fields {
			if strings.Contains(body, "value-of-"+field) {
				got = append(got, field)
			}
		}
		if strings.Join(got, " ") != tc.want || !strings.Contains(body, "N00001") {
			t.Errorf("%+v: sent %q", tc, body)
		}
		if m["AirframesAnnotator.Origin"] != "value-of-Origin" {
			t.Error("the message itself was changed")
		}
	}
}

// A reply that names only a longer window says nothing against the pace.
func TestAirframesKeepsItsPace(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("RateLimit-Policy", "minute;q=200;w=60, hour;q=5000;w=3600")
		w.Header().Set("RateLimit", "hour;a=4999;w=1980")
		_, _ = io.WriteString(w, `{}`)
	}
	a, s := AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL}, newStore()
	if _, err := a.Annotate(s, refMessage("ABC123", "")); err != nil {
		t.Fatal(err)
	}
	if got := s.kept[airframesKey{f.URL}].(*airframesPace).interval; got != airframesInterval {
		t.Errorf("interval %v, want %v", got, airframesInterval)
	}
}

func TestAirframesKeepsTheURLsQuery(t *testing.T) {
	f := airframesServer(t)
	a := AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL + "?mine=1"}
	if _, err := a.Annotate(newStore(), airframesMessage("ABC123", "", "AA42")); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"mine=1", "mine=1&icao=ABC123&timeframe=last-6-hours&limit=10"} {
		if got := f.all()[i].Query; got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// Without a flight number the newest route may be the previous leg's.
func TestAirframesNeedsAFlightForARoute(t *testing.T) {
	f := airframesServer(t)
	a := AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL}
	got, err := a.Annotate(newStore(), airframesMessage("ABC123", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range airframesRouteFields {
		if value, ok := got[a.Name()+"."+field]; ok {
			t.Errorf("%s = %v", field, value)
		}
	}
	if n := len(f.all()); n != 1 {
		t.Errorf("%d requests, want only the aircraft's", n)
	}
}

// The web feed has no login, so it gets no looked-up route either.
func TestFeedHasNoAirframesRoute(t *testing.T) {
	m := APMessage{"AirframesAnnotator.TypeCode": "kept-type"}
	for _, field := range airframesRouteFields {
		m["AirframesAnnotator."+field] = "route-" + field
	}
	feed := &messageFeed{}
	feed.publish(m, 0, "")
	if got := string(feed.recent[0]); strings.Contains(got, "route-") || !strings.Contains(got, "kept-type") {
		t.Error(got)
	}
	if m["AirframesAnnotator.Origin"] != "route-Origin" {
		t.Error("the message itself was changed")
	}
}

// A later step that selects Airframes fields gets the credit with them.
func TestFilterKeepsTheAirframesCredit(t *testing.T) {
	message := func() APMessage {
		return APMessage{"AirframesAnnotator.TypeCode": "C680", "AirframesAnnotator.Model": "JET 1",
			"AirframesAnnotator.Credit": airframesCredit, ACARSProcessorPrefix + "TailCode": "N00001"}
	}
	for _, tc := range []struct {
		selected []string
		credit   bool
	}{
		{[]string{"AirframesAnnotator.TypeCode"}, true},
		{[]string{ACARSProcessorPrefix + "TailCode"}, false},
	} {
		m := message()
		if _, _, err := (FilterStep{SelectedFields: tc.selected}).Filter(nil, m); err != nil {
			t.Fatal(err)
		}
		if _, ok := m["AirframesAnnotator.Credit"]; ok != tc.credit || m["AirframesAnnotator.Model"] != nil {
			t.Errorf("%v: %v", tc.selected, m)
		}
	}
}
