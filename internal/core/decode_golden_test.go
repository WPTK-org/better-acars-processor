package core_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestDecodeGolden(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	decoders := map[string]func(*testing.T, string) core.APMessage{
		"acars": func(t *testing.T, data string) core.APMessage { return testutil.DecodeACARS(t, data).Prepare() },
		"vdlm2": func(t *testing.T, data string) core.APMessage { return testutil.DecodeVDLM2(t, data).Prepare() },
	}
	for kind, prepare := range decoders {
		for _, path := range testutil.Samples(t, kind) {
			t.Run(path, func(t *testing.T) {
				got := prepare(t, testutil.ReadFile(t, path))
				testutil.CompareGolden(t, strings.TrimSuffix(path, ".json")+".golden.json", got)
			})
		}
	}
}

func TestDecodeEmptyObject(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for kind, m := range map[string]core.APMessage{
		"acars": testutil.DecodeACARS(t, `{}`).Prepare(),
		"vdlm2": testutil.DecodeVDLM2(t, `{}`).Prepare(),
	} {
		for _, field := range []string{"TailCode", "MessageText", "FlightNumber"} {
			if got := core.GetAPMessageCommonFieldAsString(m, field); got != "" {
				t.Errorf("%s %s = %q, want empty", kind, field, got)
			}
		}
	}
}

// Receiving a message asks nothing of an outside service. The photo keys stay,
// empty, for the lookup that runs after the filters.
func TestPrepareMakesNoRequest(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("asked for %s", r.URL)
		return nil, errors.New("no network")
	})

	acars := testutil.DecodeACARS(t, `{"tail":".N00001"}`).Prepare()
	vdlm2 := testutil.DecodeVDLM2(t, `{"vdl2":{"avlc":{"acars":{"reg":".N00001"}}}}`).Prepare()
	for _, m := range []core.APMessage{acars, vdlm2} {
		common(t, m, map[string]any{"ThumbnailLink": "", "ImageLink": ""})
	}
}
