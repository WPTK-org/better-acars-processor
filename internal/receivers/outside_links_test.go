package receivers_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Photo links come from outside services. A template may put a link into JSON
// without json, so one that would break it is left out.
func TestLinksFromServicesCannotBreakJSON(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for link, kept := range map[string]bool{
		"https://example.invalid/photo?a=1&b=%22": true,
		`https://example.invalid/"quoted"`:        false,
		`https://example.invalid/?q=back\slash`:   false,
		"https://example.invalid/line\nbreak":     false,
		"https://example.invalid/?q=a b":          false,
		"javascript:alert(1)":                     false,
	} {
		want := ""
		if kept {
			want = link
		}
		quoted, err := json.Marshal(link)
		if err != nil {
			t.Fatal(err)
		}

		testutil.FakePlanespotters(t, 200, `{"photos":[{"thumbnail_large":{"src":`+string(quoted)+`},"link":`+string(quoted)+`}]}`)
		m := core.APMessage{core.ACARSProcessorPrefix + "TailCode": "N00001"}
		receivers.AddPhotoLinks(core.NewStore(), m)
		for _, field := range []string{"ThumbnailLink", "ImageLink"} {
			if got := core.AsText(m[core.ACARSProcessorPrefix+field]); got != want {
				t.Errorf("planespotters %q: %s = %q", link, field, got)
			}
		}

		f := testutil.NewFakeServer(t)
		f.Respond = func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"response":{"aircraft":{"url_photo":` + string(quoted) + `,"url_photo_thumbnail":` + string(quoted) + `}}}`))
		}
		m, err = annotators.ADSBdbAnnotator{Enabled: true, URL: f.URL}.Annotate(core.NewStore(), testutil.FlightMessage("N00001", ""))
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"ADSBdbAnnotator.Aircraft.PhotoLink", "ADSBdbAnnotator.Aircraft.ThumbnailLink"} {
			if got := core.AsText(m[field]); got != want {
				t.Errorf("adsbdb %q: %s = %q", link, field, got)
			}
		}
	}
}
