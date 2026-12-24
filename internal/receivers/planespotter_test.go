package receivers_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

var photoLink = core.ACARSProcessorPrefix + "ImageLink"

// photoOf is the photo link a message about the aircraft gets.
func photoOf(s *core.Store, registration string) any {
	m := core.APMessage{core.ACARSProcessorPrefix + "TailCode": registration}
	receivers.AddPhotoLinks(s, m)
	return m[photoLink]
}

func TestPhotoLookupIsCached(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for name, tc := range map[string]struct {
		status int
		body   string
		want   any
		kept   time.Duration
	}{
		"found":    {200, testutil.OnePhoto, "https://example.invalid/photo", 24 * time.Hour},
		"no photo": {200, `{"photos":[]}`, nil, time.Hour},
		"unknown":  {404, `{"error":"made up"}`, nil, time.Hour},
	} {
		asked := testutil.FakePlanespotters(t, tc.status, tc.body)
		s, now := core.NewStore(), time.Now()
		core.Keep(s, core.ReplyKey{Host: "api.planespotters.net"}, core.NewTTLCache[[]byte]).Now = func() time.Time { return now }
		for _, wait := range []time.Duration{0, tc.kept - time.Second, 2 * time.Second} {
			now = now.Add(wait)
			if got := photoOf(s, "N00001"); got != tc.want {
				t.Errorf("%s: photo %v, want %v", name, got, tc.want)
			}
		}
		if len(*asked) != 2 {
			t.Errorf("%s: %d requests, want 2", name, len(*asked))
		}
	}
}

// Photos are looked up for every message that is sent, by the worker that sends
// it. A site that refuses or hangs is left alone for every aircraft.
func TestPhotoSiteThatFailsIsLeftAlone(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	for name, status := range map[string]int{"too many": 429, "refused": 403, "broken": 503, "hung": 0} {
		asked := 0
		http.DefaultTransport = testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
			asked++
			if status == 0 {
				return nil, context.DeadlineExceeded
			}
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		})
		s := core.NewStore()
		for _, registration := range []string{"N00001", "N00002", "N00003"} {
			if got := photoOf(s, registration); got != nil {
				t.Errorf("%s: photo %v", name, got)
			}
		}
		if asked != 1 {
			t.Errorf("%s: %d requests for three aircraft, want 1", name, asked)
		}
	}
}

func TestPhotoLookupRegistration(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	asked := testutil.FakePlanespotters(t, 200, testutil.OnePhoto)
	s := core.NewStore()
	for _, reg := range []string{"", ".", "..", "~abc123", "A/B"} {
		photoOf(s, reg)
	}
	if len(*asked) != 1 || (*asked)[0] != "/pub/photos/reg/A%2FB" {
		t.Errorf("asked for %q, want only the escaped A/B", *asked)
	}
}

// The lookup happens when a message is sent, after the filters.
func TestReceiverStepAddsPhotoLinks(t *testing.T) {
	thumb, image := core.ACARSProcessorPrefix+"ThumbnailLink", core.ACARSProcessorPrefix+"ImageLink"
	testutil.UseConfig(t, config.Config{})
	for name, tc := range map[string]struct {
		fields   core.APMessage
		selected []string
		want     any
		requests int
	}{
		"empty keys":   {core.APMessage{thumb: "", image: ""}, nil, "https://example.invalid/thumb.jpg", 1},
		"no keys":      {core.APMessage{}, nil, "https://example.invalid/thumb.jpg", 1},
		"already set":  {core.APMessage{thumb: "x", image: "y"}, nil, "x", 0},
		"not selected": {core.APMessage{}, []string{core.ACARSProcessorPrefix + "TailCode"}, nil, 0},
		"selected":     {core.APMessage{thumb: ""}, []string{thumb}, "https://example.invalid/thumb.jpg", 1},
	} {
		asked := testutil.FakePlanespotters(t, 200, testutil.OnePhoto)
		core.Settings.ACARSHub.ACARS.SelectedFields = tc.selected
		m := tc.fields
		m[core.ACARSProcessorPrefix+"TailCode"] = "N00001"
		f := testutil.NewFakeServer(t)
		w := receivers.WebHookReceiver{URL: f.URL, Method: "POST", PayloadGoTemplate: "x"}
		state := core.NewStore()
		for range 2 { // two steps, one lookup
			if err := (receivers.ReceiverStep{Webhook: w}).Send(state, core.Delivery{Message: m}); err != nil {
				t.Fatal(err)
			}
		}
		if m[thumb] != tc.want || len(*asked) != tc.requests {
			t.Errorf("%s: thumbnail %v after %d requests, want %v after %d", name, m[thumb], len(*asked), tc.want, tc.requests)
		}
	}
}

// PhotoLookup is on unless the config says false, and then nothing is asked.
func TestPhotoLookupSetting(t *testing.T) {
	for name, c := range map[string]struct {
		set  *bool
		want string
	}{"unset": {nil, "https://example.invalid/photo"}, "on": {new(true), "https://example.invalid/photo"}, "off": {new(false), ""}} {
		testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{PhotoLookup: c.set}})
		asked := testutil.FakePlanespotters(t, 200, testutil.OnePhoto)
		m := testutil.DecodeACARS(t, `{"tail":".N00001","text":"MADE UP"}`).Prepare()
		f := testutil.NewFakeServer(t)
		step := receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: f.URL, Method: "POST", PayloadGoTemplate: `{{ index . "ACARSProcessor.ImageLink" }}`}}
		if err := step.Send(core.NewStore(), core.Delivery{Message: m}); err != nil {
			t.Fatal(err)
		}
		if got := testutil.OnlyRequest(t, f).Body; got != c.want || (len(*asked) == 0) != (name == "off") {
			t.Errorf("%s: sent %q after asking for %q, want %q", name, got, *asked, c.want)
		}
	}
}

// A photo goes out with the name of who took it, in a field and, where Discord
// shows the photo, below it: with a template and with only the photo's fields
// selected too.
func TestPhotoIsCredited(t *testing.T) {
	const credit = "Made Up Person, planespotters.net"
	testutil.UseConfig(t, config.Config{})
	core.Settings.ACARSHub.ACARS.SelectedFields = []string{core.ACARSProcessorPrefix + "ThumbnailLink"}
	for name, c := range map[string]struct{ photos, want string }{
		"photo":    {testutil.OnePhoto, credit},
		"no name":  {strings.Replace(testutil.OnePhoto, "Made Up Person", "", 1), "planespotters.net"},
		"no photo": {`{"photos":[]}`, ""},
		// It is shown in posts, so it is as clean as any text of a service.
		"line breaks and marks": {strings.Replace(testutil.OnePhoto, "Made Up Person", `\u202eMade\nUp\u200b\u0007 Person\u2069`, 1), credit},
		"nothing but marks":     {strings.Replace(testutil.OnePhoto, "Made Up Person", `\u200f\n\u202e`, 1), "planespotters.net"},
		"long name":             {strings.Replace(testutil.OnePhoto, "Made Up Person", strings.Repeat("M", 300), 1), strings.Repeat("M", 99) + "…, planespotters.net"},
	} {
		testutil.FakePlanespotters(t, 200, c.photos)
		m := testutil.TextMessage("MADE UP")
		m[core.ACARSProcessorPrefix+"TailCode"], m[core.ACARSProcessorPrefix+"ThumbnailLink"] = "N00001", ""
		receivers.AddPhotoLinks(core.NewStore(), m)
		if got := core.AsText(m[core.ACARSProcessorPrefix+"ImageCredit"]); got != c.want {
			t.Errorf("%s: credit %q, want %q", name, got, c.want)
		}
		embed := testutil.DiscordPayloadOf(t, receivers.DiscordReceiver{Embed: true, MessageGoTemplate: "x"}, m).Embeds[0]
		if (embed.Thumbnail != nil) != (c.want != "") {
			t.Errorf("%s: thumbnail %v", name, embed.Thumbnail)
		}
		got := ""
		if embed.Footer != nil {
			got = embed.Footer.Text
		}
		if want := strings.TrimSuffix("Photo: "+c.want, "Photo: "); got != want {
			t.Errorf("%s: footer %q, want %q", name, got, want)
		}
	}
}

func TestReceiverStepWithoutReceiversLooksNothingUp(t *testing.T) {
	asked := testutil.FakePlanespotters(t, 200, testutil.OnePhoto)
	testutil.UseConfig(t, config.Config{})
	if err := (receivers.ReceiverStep{}).Send(core.NewStore(), core.Delivery{Message: testutil.ReceivedMessage()}); err != nil || len(*asked) != 0 {
		t.Errorf("error %v, requests %v", err, *asked)
	}
}

// A slow photo site must not hold a message for the full HTTP timeout.
func TestPhotoLookupHasAShortTimeout(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	var left time.Duration
	http.DefaultTransport = testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if deadline, ok := r.Context().Deadline(); ok {
			left = time.Until(deadline)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(testutil.OnePhoto)), Request: r}, nil
	})
	photoOf(core.NewStore(), "N00001")
	if left <= 0 || left > 5*time.Second {
		t.Errorf("the lookup had %s, want at most 5s", left)
	}
}
