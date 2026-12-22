package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// fakePlanespotters answers photo lookups and records the paths asked for.
func fakePlanespotters(t *testing.T, status int, body string) *[]string {
	t.Helper()
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	asked := &[]string{}
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != "api.planespotters.net" {
			return old.RoundTrip(r)
		}
		*asked = append(*asked, r.URL.EscapedPath())
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	return asked
}

const onePhoto = `{"photos":[{"thumbnail_large":{"src":"https://example.invalid/thumb.jpg"},"link":"https://example.invalid/photo"}]}`

func TestPhotoLookupIsCached(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		found  bool
		kept   time.Duration
	}{
		"found":    {200, onePhoto, true, 24 * time.Hour},
		"no photo": {200, `{"photos":[]}`, false, time.Hour},
		"refused":  {429, onePhoto, false, 5 * time.Minute},
	} {
		asked := fakePlanespotters(t, tc.status, tc.body)
		photos, now := newPhotoCache(), time.Now()
		photos.now = func() time.Time { return now }
		for _, wait := range []time.Duration{0, tc.kept - time.Second, 2 * time.Second} {
			now = now.Add(wait)
			if got := photos.getImageByRegistration("N00001") != nil; got != tc.found {
				t.Errorf("%s: found = %v", name, got)
			}
		}
		if len(*asked) != 2 {
			t.Errorf("%s: %d requests, want 2", name, len(*asked))
		}
	}
}

func TestPhotoLookupRegistration(t *testing.T) {
	asked := fakePlanespotters(t, 200, onePhoto)
	photos := newPhotoCache()
	for _, reg := range []string{"", ".", "..", "~abc123", "A/B"} {
		photos.getImageByRegistration(reg)
	}
	if len(*asked) != 1 || (*asked)[0] != "/pub/photos/reg/A%2FB" {
		t.Errorf("asked for %q, want only the escaped A/B", *asked)
	}
}

// The lookup happens when a message is sent, after the filters.
func TestReceiverStepAddsPhotoLinks(t *testing.T) {
	thumb, image := ACARSProcessorPrefix+"ThumbnailLink", ACARSProcessorPrefix+"ImageLink"
	useConfig(t, Config{})
	for name, tc := range map[string]struct {
		fields   APMessage
		selected []string
		want     any
		requests int
	}{
		"empty keys":   {APMessage{thumb: "", image: ""}, nil, "https://example.invalid/thumb.jpg", 1},
		"no keys":      {APMessage{}, nil, "https://example.invalid/thumb.jpg", 1},
		"already set":  {APMessage{thumb: "x", image: "y"}, nil, "x", 0},
		"not selected": {APMessage{}, []string{ACARSProcessorPrefix + "TailCode"}, nil, 0},
		"selected":     {APMessage{thumb: ""}, []string{thumb}, "https://example.invalid/thumb.jpg", 1},
	} {
		asked := fakePlanespotters(t, 200, onePhoto)
		config.ACARSProcessorSettings.ACARSHub.ACARS.SelectedFields = tc.selected
		m := tc.fields
		m[ACARSProcessorPrefix+"TailCode"] = "N00001"
		f := newFakeServer(t)
		w := WebHookReceiver{URL: f.URL, Method: "POST", PayloadGoTemplate: "x"}
		state := newStore()
		for range 2 { // two steps, one lookup
			if err := (ReceiverStep{Webhook: w}).Send(state, Delivery{Message: m}); err != nil {
				t.Fatal(err)
			}
		}
		if m[thumb] != tc.want || len(*asked) != tc.requests {
			t.Errorf("%s: thumbnail %v after %d requests, want %v after %d", name, m[thumb], len(*asked), tc.want, tc.requests)
		}
	}
}

func TestReceiverStepWithoutReceiversLooksNothingUp(t *testing.T) {
	asked := fakePlanespotters(t, 200, onePhoto)
	useConfig(t, Config{})
	if err := (ReceiverStep{}).Send(newStore(), Delivery{Message: receivedMessage()}); err != nil || len(*asked) != 0 {
		t.Errorf("error %v, requests %v", err, *asked)
	}
}

// A slow photo site must not hold a message for the full HTTP timeout.
func TestPhotoLookupHasAShortTimeout(t *testing.T) {
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	var left time.Duration
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if deadline, ok := r.Context().Deadline(); ok {
			left = time.Until(deadline)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(onePhoto)), Request: r}, nil
	})
	newPhotoCache().getImageByRegistration("N00001")
	if left <= 0 || left > 5*time.Second {
		t.Errorf("the lookup had %s, want at most 5s", left)
	}
}
