package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

// Photo links come from outside services. A template may put a link into JSON
// without json, so one that would break it is left out.
func TestLinksFromServicesCannotBreakJSON(t *testing.T) {
	useConfig(t, Config{})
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

		fakePlanespotters(t, 200, `{"photos":[{"thumbnail_large":{"src":`+string(quoted)+`},"link":`+string(quoted)+`}]}`)
		m := APMessage{ACARSProcessorPrefix + "TailCode": "N00001"}
		addPhotoLinks(newStore(), m)
		for _, field := range []string{"ThumbnailLink", "ImageLink"} {
			if got := asText(m[ACARSProcessorPrefix+field]); got != want {
				t.Errorf("planespotters %q: %s = %q", link, field, got)
			}
		}

		f := newFakeServer(t)
		f.respond = func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"response":{"aircraft":{"url_photo":` + string(quoted) + `,"url_photo_thumbnail":` + string(quoted) + `}}}`))
		}
		m, err = ADSBdbAnnotator{Enabled: true, URL: f.URL}.Annotate(newStore(), flightMessage("N00001", ""))
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"ADSBdbAnnotator.Aircraft.PhotoLink", "ADSBdbAnnotator.Aircraft.ThumbnailLink"} {
			if got := asText(m[field]); got != want {
				t.Errorf("adsbdb %q: %s = %q", link, field, got)
			}
		}
	}
}
