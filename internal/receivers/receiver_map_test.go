package receivers_test

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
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

// The map goes by the same position as the geofence and the tracks: the one in
// the message, unless the ground sent it, and else the annotator's.
func TestMapPosition(t *testing.T) {
	s := receivers.StaticMap{MapURL: "https://maps.example.invalid/{lat}/{lon}"}
	decoded := core.APMessage{"DecodedLatitude": 40.5, "DecodedLongitude": -75.5}
	adsb := core.APMessage{"AircraftLatitude": 41.0, "AircraftLongitude": -76.0}
	for name, c := range map[string]struct {
		from string
		has  []core.APMessage
		want string
	}{
		"the message's":               {core.FromAircraft, []core.APMessage{decoded}, "40.5, -75.5"},
		"the annotator's":             {core.FromAircraft, []core.APMessage{adsb}, "41, -76"},
		"both":                        {core.FromAircraft, []core.APMessage{decoded, adsb}, "40.5, -75.5"},
		"both, sent by the ground":    {core.FromGroundStation, []core.APMessage{decoded, adsb}, "41, -76"},
		"sent by the ground, no more": {core.FromGroundStation, []core.APMessage{decoded}, ""},
	} {
		m := core.APMessage{core.ACARSProcessorPrefix + "From": c.from}
		for _, fields := range c.has {
			for field, value := range fields {
				m[core.ACARSProcessorPrefix+field] = value
			}
		}
		address := ""
		if c.want != "" {
			address = "https://maps.example.invalid/" + strings.ReplaceAll(c.want, ", ", "/")
		}
		if gotAddress, got := s.MapFor(core.Delivery{Message: m}); got != c.want || gotAddress != address {
			t.Errorf("%s: %q %q, want %q", name, gotAddress, got, c.want)
		}
	}
}

// Who sent a message is known to the map also when SelectedFields leaves it out,
// and what SelectedFields leaves out of the position is not drawn.
func TestMapWithSelectedFields(t *testing.T) {
	latitude, longitude := core.ACARSProcessorPrefix+"DecodedLatitude", core.ACARSProcessorPrefix+"DecodedLongitude"
	for name, c := range map[string]struct {
		blockID  string
		selected []string
		drawn    bool
	}{
		"from the aircraft":          {"1", []string{latitude, longitude}, true},
		"from the ground":            {"A", []string{latitude, longitude}, false},
		"without a position in them": {"1", []string{latitude}, false},
	} {
		f := testutil.NewFakeServer(t)
		testutil.UseConfig(t, config.Config{})
		core.Settings.ACARSHub.ACARS.SelectedFields = c.selected
		m := testutil.DecodeACARS(t, `{"label":"80","block_id":"`+c.blockID+`","text":"3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ\r\n/POS N 30.500W 81.750/ALT 35000"}`)
		app.NewPipeline([]config.ProcessingStep{{Send: receivers.ReceiverStep{Discord: receivers.DiscordReceiver{URL: f.URL, Embed: true,
			StaticMap: receivers.StaticMap{MapURL: "https://maps.example.invalid/{lat}/{lon}"}}}}}, core.NewStore()).Process(core.NewItem(&m))
		if body := testutil.OnlyRequest(t, f).Body; strings.Contains(string(body), "maps.example.invalid/30.5/-81.75") != c.drawn {
			t.Errorf("%s: %s", name, body)
		}
	}
}
