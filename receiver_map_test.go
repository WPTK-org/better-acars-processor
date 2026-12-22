package main

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func positionMessage() APMessage {
	m := receivedMessage()
	m[ACARSProcessorPrefix+"AircraftLatitude"] = 12.5
	m[ACARSProcessorPrefix+"AircraftLongitude"] = -45.25
	return m
}

func TestDiscordMap(t *testing.T) {
	d := DiscordReceiver{Embed: true, StaticMap: StaticMap{MapURL: "https://maps.example.invalid/{lat}/{lon}"}}
	got := decodeDiscord(t, sentToDiscord(t, d, positionMessage()))
	if image := got.Embeds[0].Image; image == nil || image.URL != "https://maps.example.invalid/12.5/-45.25" {
		t.Errorf("image = %+v", image)
	}
	if got := decodeDiscord(t, sentToDiscord(t, d, receivedMessage())); got.Embeds[0].Image != nil {
		t.Error("a map without a position")
	}
}

// The picture is uploaded with the post; a post goes out without it when it
// cannot be had, and the address, which can hold a key, is not logged.
func TestMastodonMap(t *testing.T) {
	for name, tc := range map[string]struct {
		mapStatus, uploadStatus int
		media                   string
	}{
		"uploaded":     {200, 200, "7"},
		"no picture":   {500, 200, ""},
		"upload fails": {200, 500, ""},
	} {
		logs := captureLogs(t)
		f := newFakeServer(t)
		f.respond = func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/map":
				w.WriteHeader(tc.mapStatus)
				_, _ = io.WriteString(w, "made-up picture")
			case "/api/v2/media":
				w.WriteHeader(tc.uploadStatus)
				_, _ = io.WriteString(w, `{"id":"7"}`)
			default:
				_, _ = io.WriteString(w, `{"id":"1"}`)
			}
		}
		mr := MastodonReceiver{Server: f.URL, PostGoTemplate: "made up",
			StaticMap: StaticMap{MapURL: f.URL + "/map?lat={lat}&lon={lon}&key=made-up-key"}}
		if err := send(mr, newStore(), positionMessage()); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var upload, post string
		for len(f.requests) > 0 {
			switch r := <-f.requests; r.Path {
			case "/api/v2/media":
				upload = r.Body
			case "/api/v1/statuses":
				post = r.Body
			}
		}
		form, err := url.ParseQuery(post)
		if err != nil {
			t.Fatal(err)
		}
		if got := form.Get("media_ids[]"); got != tc.media {
			t.Errorf("%s: media %q in %s", name, got, post)
		}
		if tc.mapStatus == 200 && (!strings.Contains(upload, "made-up picture") || !strings.Contains(upload, "12.5, -45.25")) {
			t.Errorf("%s: upload %q", name, upload)
		}
		if strings.Contains(logs.String(), "made-up-key") {
			t.Errorf("%s: the address was logged", name)
		}
	}
}

func TestMapURLNeedsBothPlaces(t *testing.T) {
	d := DiscordReceiver{StaticMap: StaticMap{MapURL: "https://example.invalid/{lat}"}}
	if got := d.info().problems; len(got) != 1 {
		t.Error(got)
	}
}

// A map server that does not answer costs the post its map, not the post.
func TestMastodonSlowMap(t *testing.T) {
	old := mapTimeout
	t.Cleanup(func() { mapTimeout = old })
	mapTimeout = 100 * time.Millisecond
	f := newFakeServer(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/map" {
			<-release
		}
		_, _ = io.WriteString(w, `{"id":"1"}`)
	}
	mr := MastodonReceiver{Server: f.URL, PostGoTemplate: "made up",
		StaticMap: StaticMap{MapURL: f.URL + "/map?lat={lat}&lon={lon}"}}
	start := time.Now()
	if err := send(mr, newStore(), positionMessage()); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("posted after %s", took)
	}
}

// Without an annotator's position the one in the message is used.
func TestMapUsesDecodedPosition(t *testing.T) {
	s := StaticMap{MapURL: "https://maps.example.invalid/{lat}/{lon}"}
	m := APMessage{ACARSProcessorPrefix + "DecodedLatitude": 40.5, ACARSProcessorPrefix + "DecodedLongitude": -75.5}
	if address, position := s.mapFor(m); address != "https://maps.example.invalid/40.5/-75.5" || position != "40.5, -75.5" {
		t.Errorf("%q %q", address, position)
	}
	m[ACARSProcessorPrefix+"AircraftLatitude"], m[ACARSProcessorPrefix+"AircraftLongitude"] = 41.0, -76.0
	if _, position := s.mapFor(m); position != "41, -76" {
		t.Errorf("%q", position)
	}
}
