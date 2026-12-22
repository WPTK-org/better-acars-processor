package core_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

const oneAircraft = `{"hex":"abc123","r":"N00001","lat":51.5,"lon":-0.25}`

func TestMapLinks(t *testing.T) {
	f := testutil.ServeJSON(t, `{"aircraft":[`+oneAircraft+`],"ac":[`+oneAircraft+`]}`)
	testutil.PointADSBAt(t, f)
	public := "https://maps.example/tar1090"
	for name, tc := range map[string]struct {
		annotator core.Annotator
		tar1090   string
	}{
		"tar1090":                    {annotators.Tar1090Annotator{URL: f.URL, PublicURL: public}, public + "/?icao=abc123&zoom=9"},
		"tar1090 without PublicURL":  {annotators.Tar1090Annotator{URL: f.URL}, ""},
		"ADS-B Exchange":             {annotators.ADSBExchangeAnnotator{APIKey: "made-up"}, ""},
		"provider list, own tar1090": {annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{{Name: "tar1090", URL: f.URL, PublicURL: public + "/"}}}, public + "/?icao=abc123&zoom=9"},
		"provider list, a service":   {annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{{Name: "adsb.fi", URL: f.URL, PublicURL: public}}}, ""},
	} {
		m, err := tc.annotator.Annotate(core.NewStore(), testutil.ReceivedMessage())
		if err != nil {
			t.Fatal(err)
		}
		for field, want := range map[string]string{
			"Tar1090Link":      tc.tar1090,
			"ADSBExchangeLink": "https://globe.adsbexchange.com/?icao=abc123",
			"OSMLink":          "https://www.openstreetmap.org/?mlat=51.500000&mlon=-0.250000#map=10/51.500000/-0.250000",
			"GoogleMapsLink":   "https://www.google.com/maps/search/?api=1&query=51.500000%2C-0.250000",
		} {
			if got := core.GetAPMessageCommonFieldAsString(m, field); got != want {
				t.Errorf("%s: %s = %q, want %q", name, field, got, want)
			}
		}
	}
}

// Without a position, or with an address that is not a real one, there is
// nothing to link to.
func TestMapLinksNeedSomething(t *testing.T) {
	if got := core.MakeMapLinks("A", "http://example.invalid/", "~abc123", 0, 0); len(got) != 0 {
		t.Errorf("links = %v", got)
	}
}

func TestPublicURLKeepsItsQuery(t *testing.T) {
	for public, want := range map[string]string{
		"https://maps.example/?layer=a%20b&hideSidebar": "https://maps.example/?layer=a%20b&hideSidebar&icao=abc123&zoom=9",
		"https://maps.example/tar1090?key=1#top":        "https://maps.example/tar1090/?key=1&icao=abc123&zoom=9#top",
	} {
		if got := core.MakeMapLinks("A", public, "abc123", 0, 0)["A.Tar1090Link"]; got != want {
			t.Errorf("%s: %v, want %s", public, got, want)
		}
	}
}
