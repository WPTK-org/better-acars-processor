package receivers_test

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func positionMessage() core.APMessage {
	m := testutil.ReceivedMessage()
	m[core.ACARSProcessorPrefix+"AircraftLatitude"] = 12.5
	m[core.ACARSProcessorPrefix+"AircraftLongitude"] = -45.25
	return m
}

func TestDiscordMap(t *testing.T) {
	d := receivers.DiscordReceiver{Embed: true, StaticMap: receivers.StaticMap{MapURL: "https://maps.example.invalid/{lat}/{lon}"}}
	got := testutil.DecodeDiscord(t, sentToDiscord(t, d, positionMessage()))
	if image := got.Embeds[0].Image; image == nil || image.URL != "https://maps.example.invalid/12.5/-45.25" {
		t.Errorf("image = %+v", image)
	}
	if got := testutil.DecodeDiscord(t, sentToDiscord(t, d, testutil.ReceivedMessage())); got.Embeds[0].Image != nil {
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
		logs := testutil.CaptureLogs(t)
		f := testutil.NewFakeServer(t)
		f.Respond = func(w http.ResponseWriter, r *http.Request) {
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
		mr := receivers.MastodonReceiver{Server: f.URL, PostGoTemplate: "made up",
			StaticMap: receivers.StaticMap{MapURL: f.URL + "/map?lat={lat}&lon={lon}&key=made-up-key"}}
		if err := testutil.Send(mr, core.NewStore(), positionMessage()); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var upload, post string
		for len(f.Requests) > 0 {
			switch r := <-f.Requests; r.Path {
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
	d := receivers.DiscordReceiver{StaticMap: receivers.StaticMap{MapURL: "https://example.invalid/{lat}"}}
	if got := d.Info().Problems; len(got) != 1 {
		t.Error(got)
	}
}

// A map server that does not answer costs the post its map, not the post.
func TestMastodonSlowMap(t *testing.T) {
	old := receivers.MapTimeout
	t.Cleanup(func() { receivers.MapTimeout = old })
	receivers.MapTimeout = 100 * time.Millisecond
	f := testutil.NewFakeServer(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/map" {
			<-release
		}
		_, _ = io.WriteString(w, `{"id":"1"}`)
	}
	mr := receivers.MastodonReceiver{Server: f.URL, PostGoTemplate: "made up",
		StaticMap: receivers.StaticMap{MapURL: f.URL + "/map?lat={lat}&lon={lon}"}}
	start := time.Now()
	if err := testutil.Send(mr, core.NewStore(), positionMessage()); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("posted after %s", took)
	}
}

// Without an annotator's position the one in the message is used.
func TestMapUsesDecodedPosition(t *testing.T) {
	s := receivers.StaticMap{MapURL: "https://maps.example.invalid/{lat}/{lon}"}
	m := core.APMessage{core.ACARSProcessorPrefix + "DecodedLatitude": 40.5, core.ACARSProcessorPrefix + "DecodedLongitude": -75.5}
	if address, position := s.MapFor(m); address != "https://maps.example.invalid/40.5/-75.5" || position != "40.5, -75.5" {
		t.Errorf("%q %q", address, position)
	}
	m[core.ACARSProcessorPrefix+"AircraftLatitude"], m[core.ACARSProcessorPrefix+"AircraftLongitude"] = 41.0, -76.0
	if _, position := s.MapFor(m); position != "41, -76" {
		t.Errorf("%q", position)
	}
}
