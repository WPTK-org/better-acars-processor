package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeOpenSky makes f both OpenSky and where its tokens come from.
func fakeOpenSky(t *testing.T, f *fakeServer) {
	t.Helper()
	tokenURL, domain := openskyTokenURL, openskyDomain
	openskyTokenURL, openskyDomain = f.URL+"/token", "127.0.0.1"
	t.Cleanup(func() { openskyTokenURL, openskyDomain = tokenURL, domain })
}

func TestOpenSky(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			_, _ = io.WriteString(w, `{"access_token":"made-up-token","expires_in":1800}`)
		case r.URL.Query().Get("icao24") == "abc123":
			_, _ = io.WriteString(w, `{"states":[["abc123","MADE1  ","Nowhere",1,1,10.5,50.25,1000,false,100,90,0,null,1100,"1200",false,0]]}`)
		case r.URL.Query().Get("icao24") == "abc124":
			w.Header().Set(openskyRetryHeader, "600")
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			_, _ = io.WriteString(w, `{"states":null}`)
		}
	}
	fakeOpenSky(t, f)
	a := OpenSkyAnnotator{Enabled: true, URL: f.URL, ClientID: "made-up", ClientSecret: "also-made-up", ReferenceGeolocation: "50,10"}
	s := newStore()
	for range 2 {
		got, err := a.Annotate(s, refMessage("ABC123", ""))
		if err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]any{
			a.Name() + ".Callsign": "MADE1", a.Name() + ".OriginCountry": "Nowhere", a.Name() + ".OnGround": false,
			a.Name() + ".AircraftBarometerAltitudeFeet": 3281.0, a.Name() + ".GroundSpeedKnots": 194.0,
			ACARSProcessorPrefix + "AircraftLatitude": 50.25, ACARSProcessorPrefix + "AircraftLongitude": 10.5,
		} {
			if got[key] != want {
				t.Errorf("%s = %v, want %v", key, got[key], want)
			}
		}
		if _, ok := got[ACARSProcessorPrefix+"AircraftDistanceNm"]; !ok {
			t.Error("no distance")
		}
	}
	requests := f.all()
	if len(requests) != 2 || requests[1].Header.Get("Authorization") != "Bearer made-up-token" ||
		!strings.Contains(requests[0].Body, "grant_type=client_credentials") {
		t.Errorf("%d requests: %+v", len(requests), requests)
	}
	// Not seen, and then the service says to stay away.
	for _, icao := range []string{"000001", "ABC124", "000002"} {
		if got, _ := a.Annotate(s, refMessage(icao, "")); len(got) != 2 {
			t.Errorf("%s: %v", icao, got)
		}
		s.kept[limiterKey{f.URL}].(*limiter).next = s.kept[limiterKey{f.URL}].(*limiter).next.Add(-openskyInterval * 2)
	}
	if n := len(f.all()); n != 4 {
		t.Errorf("%d requests after a 429, want 4", n)
	}
	// Without an ICAO address there is nothing to ask.
	if got, _ := a.Annotate(newStore(), refMessage("", "N00001")); len(got) != 2 {
		t.Error(got)
	}
}

func TestOpenSkyIsNotPostedPublicly(t *testing.T) {
	for extra, ok := range map[string]bool{"": false, ", AllowPublicRepost: true": true} {
		useConfig(t, Config{})
		old := configFilePath
		t.Cleanup(func() { configFilePath = old })
		configFilePath = filepath.Join(t.TempDir(), "config.yaml")
		yaml := "Steps:\n  - Annotate:\n      OpenSky: {Enabled: true" + extra + "}\n" +
			"  - Send:\n      Webhook: {URL: http://example.invalid, Public: true, AllowUnredactedPublic: true}\n"
		if err := os.WriteFile(configFilePath, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(); (err == nil) != ok {
			t.Errorf("%q: %v", extra, err)
		}
	}
}

// A token the service no longer takes is not used again.
func TestOpenSkyDropsARefusedToken(t *testing.T) {
	f := newFakeServer(t)
	tokens := 0
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			tokens++
			_, _ = fmt.Fprintf(w, `{"access_token":"token-%d","expires_in":1800}`, tokens)
		case r.Header.Get("Authorization") == "Bearer token-1":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			_, _ = io.WriteString(w, `{"states":null}`)
		}
	}
	fakeOpenSky(t, f)
	a, s := OpenSkyAnnotator{Enabled: true, URL: f.URL, ClientID: "made-up", ClientSecret: "also-made-up"}, newStore()
	_, _ = a.Annotate(s, refMessage("ABC123", ""))
	// The refusal leaves the service alone for a while; that is over.
	s.kept[limiterKey{f.URL}].(*limiter).blocked = time.Time{}
	s.kept[limiterKey{f.URL}].(*limiter).next = time.Time{}
	_, _ = a.Annotate(s, refMessage("ABC124", ""))
	requests := f.all()
	if tokens != 2 || requests[len(requests)-1].Header.Get("Authorization") != "Bearer token-2" {
		t.Errorf("%d tokens, %+v", tokens, requests)
	}
}

// Without a token nothing is asked, so nothing is counted against the day, and
// the token is not asked for again at once.
func TestOpenSkyTokenFailure(t *testing.T) {
	f := answers(t, http.StatusBadRequest, "")
	fakeOpenSky(t, f)
	a, s := OpenSkyAnnotator{Enabled: true, URL: f.URL, ClientID: "made-up", ClientSecret: "wrong"}, newStore()
	_, first := a.Annotate(s, refMessage("ABC123", ""))
	_, second := a.Annotate(s, refMessage("ABC124", ""))
	if first == nil || second != nil {
		t.Errorf("first %v, second %v", first, second)
	}
	if n := len(f.all()); n != 1 {
		t.Errorf("%d requests, want 1 for a token", n)
	}
	if used := limiterFor(s, f.URL).used; used != 0 {
		t.Errorf("%d lookups counted", used)
	}
}

// The token of an OpenSky account is for OpenSky alone.
func TestOpenSkyKeepsItsTokenFromOtherHosts(t *testing.T) {
	f := newFakeServer(t)
	old := openskyTokenURL
	openskyTokenURL = f.URL + "/token"
	t.Cleanup(func() { openskyTokenURL = old })
	a := OpenSkyAnnotator{Enabled: true, URL: f.URL, ClientID: "made-up", ClientSecret: "also-made-up"}
	_, _ = a.Annotate(newStore(), refMessage("ABC123", ""))
	requests := f.all()
	if len(requests) != 1 || requests[0].Path == "/token" || requests[0].Header.Get("Authorization") != "" {
		t.Errorf("%+v", requests)
	}
	for base, want := range map[string]bool{
		openskyURL: true, "https://api.opensky-network.org": true,
		"https://opensky-network.org.example.invalid/api": false, "https://example.invalid/opensky-network.org": false,
	} {
		if isOpenSky(base) != want {
			t.Errorf("%s: %v", base, !want)
		}
	}
}
