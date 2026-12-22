package receivers_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// What the decoders take from the text goes with it, and no map is made of it.
func TestRedactDropsWhatWasDecoded(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := (&core.ACARSMessage{AircraftTailCode: "N999ZZ", Label: "18", BlockID: "1",
		MessageText: "010203,N999ZZ/XX0001,N3130.00 W08115.00,112246,16041,370,271132"}).Prepare()
	if m[core.ACARSProcessorPrefix+"DecodedLatitude"] != 31.5 {
		t.Fatalf("not decoded: %v", m)
	}
	got := (receivers.RedactStep{Enabled: true}).Apply(m)
	for _, name := range append(slices.Clone(core.PositionFieldNames), "TranslatedText") {
		if value, ok := got[core.ACARSProcessorPrefix+name]; ok {
			t.Errorf("kept %s: %v", name, value)
		}
	}
	if address, _ := (receivers.StaticMap{MapURL: "https://example.invalid/{lat},{lon}"}).MapFor(got); address != "" {
		t.Errorf("a map: %s", address)
	}
}

// A redacted message has its kind, and its position is still known to the
// geofence, so neither filter is refused or blind after redaction.
func TestKindsAndGeofenceWorkAfterRedaction(t *testing.T) {
	out := testutil.NewFakeServer(t)
	testutil.UseConfig(t, config.Config{})
	steps := []config.ProcessingStep{
		{Redact: receivers.RedactStep{Enabled: true}},
		{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{Kinds: []string{"ACARS"}}, Geofence: testutil.Geofence("inside", testutil.TestCircle)},
			Send: testutil.DelayedWebhook(out.URL, "")},
	}
	steps[1].Filter.Geofence.FilterOnFailure = true
	if err := config.CheckOptions(config.Config{Steps: steps}); err != nil {
		t.Fatal(err)
	}
	s := core.NewStore()
	defer s.Close()
	m := testutil.At("N00001", 40, -75)
	m[core.ACARSProcessorPrefix+"Kind"] = core.KindACARS
	app.NewPipeline(steps, s).Process(core.APMessageQeueueItem{APMessage: m})
	testutil.OnlyRequest(t, out)
}

// Annotating after a hash does not make the tracks take the made-up name for
// the aircraft's.
func TestTracksKeepTheNameAfterHashing(t *testing.T) {
	testutil.TrackDB(t)
	s := core.NewStore()
	defer s.Close()
	p := app.NewPipeline([]config.ProcessingStep{
		{Redact: receivers.RedactStep{Enabled: true, Identifiers: "hash", Salt: "made-up-salt-16-characters"}},
		{Annotate: annotators.AnnotateStep{Label: annotators.LabelAnnotator{Enabled: true}}},
	}, s)
	p.Tracks = true
	p.Process(core.APMessageQeueueItem{APMessage: testutil.Fix("N00001", 0, 1, 2)})
	if code, _ := testutil.GetTrack(t, "/api/tracks/N00001"); code != 200 {
		t.Errorf("no track under the tail code: %d", code)
	}
}

// A message the geofence could not place was not checked, so it does not skip
// later filters.
func TestGeofenceWithoutAPositionIsUnsure(t *testing.T) {
	f := filters.FilterStep{Geofence: testutil.Geofence("inside", testutil.TestCircle)}
	m := testutil.Message("", "N00001", "H1", "", "MADE UP")
	if _, filtered, sure, _ := f.Run(nil, m, core.SightingOf(m)); filtered || sure {
		t.Errorf("filtered %v, sure %v", filtered, sure)
	}
	m = testutil.At("N00001", 40, -75)
	if _, filtered, sure, _ := f.Run(nil, m, core.SightingOf(m)); filtered || !sure {
		t.Errorf("in the zone: filtered %v, sure %v", filtered, sure)
	}
}

// An identifier SelectedFields leaves out is still noted for redaction.
func TestDroppedRegistrationIsNoted(t *testing.T) {
	var noted []core.Identity
	got := annotators.AddFields(core.APMessage{core.SeenKey: &noted}, annotators.AircraftDBFields{Registration: "N00001", TypeCode: "B738"},
		"AircraftDBAnnotator", []string{"AircraftDBAnnotator.TypeCode"})
	if _, kept := got["AircraftDBAnnotator.Registration"]; kept {
		t.Error("the registration was kept")
	}
	if !slices.ContainsFunc(noted, func(id core.Identity) bool { return strings.EqualFold(id.Tail, "N00001") }) {
		t.Errorf("not noted: %v", noted)
	}
}
