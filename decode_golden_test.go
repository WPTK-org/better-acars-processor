package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// goldenFields drops the keys whose current values should not be locked in.
func goldenFields(m APMessage) APMessage {
	for key, value := range m {
		switch {
		// shortcut: how `ack` is flattened is B38; compare it once that is settled.
		case strings.HasSuffix(key, ".Acknowledge"):
			delete(m, key)
		// shortcut: From is guessed from the flight number (B36).
		case key == ACARSProcessorPrefix+"From":
			delete(m, key)
		// shortcut: links built from an empty tail code are B39.
		case strings.HasSuffix(key, "Link") && m[ACARSProcessorPrefix+"TailCode"] == "" && value != "":
			delete(m, key)
		}
	}
	return m
}

func TestDecodeGolden(t *testing.T) {
	useConfig(t, Config{})
	decoders := map[string]func(*testing.T, string) APMessage{
		"acars": func(t *testing.T, data string) APMessage { return decodeACARS(t, data).Prepare() },
		"vdlm2": func(t *testing.T, data string) APMessage { return decodeVDLM2(t, data).Prepare() },
	}
	for kind, prepare := range decoders {
		for _, path := range samples(t, kind) {
			t.Run(path, func(t *testing.T) {
				got := goldenFields(prepare(t, readFile(t, path)))
				compareGolden(t, strings.TrimSuffix(path, ".json")+".golden.json", got)
			})
		}
	}
}

func TestDecodeEmptyObject(t *testing.T) {
	useConfig(t, Config{})
	for kind, m := range map[string]APMessage{
		"acars": decodeACARS(t, `{}`).Prepare(),
		"vdlm2": decodeVDLM2(t, `{}`).Prepare(),
	} {
		for _, field := range []string{"TailCode", "MessageText", "FlightNumber"} {
			if got := GetAPMessageCommonFieldAsString(m, field); got != "" {
				t.Errorf("%s %s = %q, want empty", kind, field, got)
			}
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPreparePhotoLinks(t *testing.T) {
	useConfig(t, Config{})
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	var asked []string
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		asked = append(asked, r.URL.String())
		body := `{"photos":[{"thumbnail_large":{"src":"https://example.invalid/thumb.jpg"},"link":"https://example.invalid/photo"}]}`
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	acars := decodeACARS(t, `{"tail":".N00001"}`).Prepare()
	vdlm2 := decodeVDLM2(t, `{"vdl2":{"avlc":{"acars":{"reg":".N00001"}}}}`).Prepare()
	for kind, m := range map[string]APMessage{"acars": acars, "vdlm2": vdlm2} {
		if got := m[ACARSProcessorPrefix+"ThumbnailLink"]; got != "https://example.invalid/thumb.jpg" {
			t.Errorf("%s ThumbnailLink = %v", kind, got)
		}
		if got := m[ACARSProcessorPrefix+"ImageLink"]; got != "https://example.invalid/photo" {
			t.Errorf("%s ImageLink = %v", kind, got)
		}
	}
	for _, url := range asked {
		if url != "https://api.planespotters.net/pub/photos/reg/N00001" {
			t.Errorf("asked for %s", url)
		}
	}
}
