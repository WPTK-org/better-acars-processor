package receivers_test

import (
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

func TestPhotoLookupIsCached(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		found  bool
		kept   time.Duration
	}{
		"found":    {200, testutil.OnePhoto, true, 24 * time.Hour},
		"no photo": {200, `{"photos":[]}`, false, time.Hour},
		"refused":  {429, testutil.OnePhoto, false, 5 * time.Minute},
	} {
		asked := testutil.FakePlanespotters(t, tc.status, tc.body)
		photos, now := receivers.NewPhotoCache(), time.Now()
		photos.Now = func() time.Time { return now }
		for _, wait := range []time.Duration{0, tc.kept - time.Second, 2 * time.Second} {
			now = now.Add(wait)
			if got := photos.GetImageByRegistration("N00001") != nil; got != tc.found {
				t.Errorf("%s: found = %v", name, got)
			}
		}
		if len(*asked) != 2 {
			t.Errorf("%s: %d requests, want 2", name, len(*asked))
		}
	}
}

func TestPhotoLookupRegistration(t *testing.T) {
	asked := testutil.FakePlanespotters(t, 200, testutil.OnePhoto)
	photos := receivers.NewPhotoCache()
	for _, reg := range []string{"", ".", "..", "~abc123", "A/B"} {
		photos.GetImageByRegistration(reg)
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

func TestReceiverStepWithoutReceiversLooksNothingUp(t *testing.T) {
	asked := testutil.FakePlanespotters(t, 200, testutil.OnePhoto)
	testutil.UseConfig(t, config.Config{})
	if err := (receivers.ReceiverStep{}).Send(core.NewStore(), core.Delivery{Message: testutil.ReceivedMessage()}); err != nil || len(*asked) != 0 {
		t.Errorf("error %v, requests %v", err, *asked)
	}
}

// A slow photo site must not hold a message for the full HTTP timeout.
func TestPhotoLookupHasAShortTimeout(t *testing.T) {
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	var left time.Duration
	http.DefaultTransport = testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if deadline, ok := r.Context().Deadline(); ok {
			left = time.Until(deadline)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(testutil.OnePhoto)), Request: r}, nil
	})
	receivers.NewPhotoCache().GetImageByRegistration("N00001")
	if left <= 0 || left > 5*time.Second {
		t.Errorf("the lookup had %s, want at most 5s", left)
	}
}
