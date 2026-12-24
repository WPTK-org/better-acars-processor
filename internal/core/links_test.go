package core_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestMessageLinks(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	p := core.ACARSProcessorPrefix
	for name, prepare := range map[string]func(tail, text string) core.APMessage{
		"acars": func(tail, text string) core.APMessage {
			return core.ACARSMessage{AircraftTailCode: tail, MessageText: text}.Prepare()
		},
		"vdlm2": func(tail, text string) core.APMessage {
			var v core.VDLM2Message
			v.VDL2.AVLC.ACARS.Registration, v.VDL2.AVLC.ACARS.MessageText = tail, text
			return v.Prepare()
		},
	} {
		// A foreign tail keeps its hyphen.
		m := prepare(".G-ABCD", "made up")
		for key, want := range map[string]string{
			"TrackingLink":             core.FlightAwareRoot + "G-ABCD",
			"PhotosLink":               core.FlightAwarePhotos + "G-ABCD",
			"ACARSDramaTailNumberLink": "https://live.acarsdrama.com/tags/G-ABCD",
		} {
			if got := m[p+key]; got != want {
				t.Errorf("%s %s = %v, want %s", name, key, got, want)
			}
		}
		// Radio text cannot change where a link goes.
		if got := prepare("A/B?c", "x")[p+"TrackingLink"]; got != core.FlightAwareRoot+"A%2FB%3Fc" {
			t.Errorf("%s: escaped link = %v", name, got)
		}
		m = prepare("", "")
		for _, key := range []string{"TrackingLink", "PhotosLink", "ACARSDramaTailNumberLink", "TranslateLink"} {
			if got := m[p+key]; got != "" {
				t.Errorf("%s: %s without a tail or text = %v", name, key, got)
			}
		}
		long, _ := prepare("N00001", strings.Repeat("A", 5000))[p+"TranslateLink"].(string)
		if len(long) > 1100 {
			t.Errorf("%s: translate link is %d long", name, len(long))
		}
	}
}

// Lookups ask by ICAO address first and by registration when that finds nothing.
func TestLookupsTryICAOFirst(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	message := core.APMessage{core.ACARSProcessorPrefix + "ICAO": "ABC123", core.ACARSProcessorPrefix + "TailCode": "G-ABCD"}

	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "registration") {
			_, _ = w.Write([]byte(`{"ac":[{"squawk":"1200"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"ac":[]}`))
	}
	testutil.PointADSBAt(t, f)
	m, err := annotators.ADSBExchangeAnnotator{APIKey: "made-up"}.Annotate(core.NewStore(), message)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, r := range f.All() {
		paths = append(paths, r.Path)
	}
	if want := []string{"/v2/icao/ABC123/", "/v2/registration/G-ABCD/"}; !slices.Equal(paths, want) {
		t.Errorf("asked %q, want %q", paths, want)
	}
	if m["ADSBExchangeAnnotator.Aircraft.[0].Squawk"] != "1200" {
		t.Error("the registration's answer was not used")
	}

	asked := testutil.FakePlanespotters(t, 200, testutil.OnePhoto)
	receivers.AddPhotoLinks(core.NewStore(), core.APMessage{core.ACARSProcessorPrefix + "ICAO": "ABC123", core.ACARSProcessorPrefix + "TailCode": "G-ABCD", core.ACARSProcessorPrefix + "ImageLink": ""})
	if want := []string{"/pub/photos/hex/ABC123"}; !slices.Equal(*asked, want) {
		t.Errorf("asked %q, want %q", *asked, want)
	}
	asked = testutil.FakePlanespotters(t, 200, `{"photos":[]}`)
	receivers.AddPhotoLinks(core.NewStore(), core.APMessage{core.ACARSProcessorPrefix + "ICAO": "ABC123", core.ACARSProcessorPrefix + "TailCode": "G-ABCD", core.ACARSProcessorPrefix + "ImageLink": ""})
	if want := []string{"/pub/photos/hex/ABC123", "/pub/photos/reg/G-ABCD"}; !slices.Equal(*asked, want) {
		t.Errorf("asked %q, want %q", *asked, want)
	}
}

// Every service can see what asks it, which version, and where to ask about it.
func TestUserAgent(t *testing.T) {
	want := "better-acars-processor/3.0.0 (+https://github.com/WPTK-org/better-acars-processor)"
	if got := core.UserAgent("3.0.0"); got != want {
		t.Errorf("User-Agent = %q, want %q", got, want)
	}
	f := testutil.NewFakeServer(t)
	req, err := core.NewRequest("GET", f.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := core.DoRequest(req, 100); err != nil {
		t.Fatal(err)
	}
	if got := testutil.OnlyRequest(t, f).Header.Get("User-Agent"); got != core.UserAgent("dev") {
		t.Errorf("sent %q", got)
	}
}
