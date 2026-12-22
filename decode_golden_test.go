package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// goldenFields drops the keys whose current values should not be locked in.
func goldenFields(m APMessage) APMessage {
	for key, value := range m {
		switch {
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

// Receiving a message asks nothing of an outside service. The photo keys stay,
// empty, for the lookup that runs after the filters.
func TestPrepareMakesNoRequest(t *testing.T) {
	useConfig(t, Config{})
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("asked for %s", r.URL)
		return nil, errors.New("no network")
	})

	acars := decodeACARS(t, `{"tail":".N00001"}`).Prepare()
	vdlm2 := decodeVDLM2(t, `{"vdl2":{"avlc":{"acars":{"reg":".N00001"}}}}`).Prepare()
	for _, m := range []APMessage{acars, vdlm2} {
		common(t, m, map[string]any{"ThumbnailLink": "", "ImageLink": ""})
	}
}
