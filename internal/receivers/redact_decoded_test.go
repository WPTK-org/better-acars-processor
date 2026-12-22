package main

import (
	"slices"
	"strings"
	"testing"
)

// What the decoders take from the text goes with it, and no map is made of it.
func TestRedactDropsWhatWasDecoded(t *testing.T) {
	useConfig(t, Config{})
	m := (&ACARSMessage{AircraftTailCode: "N999ZZ", Label: "18", BlockID: "1",
		MessageText: "010203,N999ZZ/XX0001,N3130.00 W08115.00,112246,16041,370,271132"}).Prepare()
	if m[ACARSProcessorPrefix+"DecodedLatitude"] != 31.5 {
		t.Fatalf("not decoded: %v", m)
	}
	got := (RedactStep{Enabled: true}).apply(m)
	for _, name := range append(slices.Clone(positionFieldNames), "TranslatedText") {
		if value, ok := got[ACARSProcessorPrefix+name]; ok {
			t.Errorf("kept %s: %v", name, value)
		}
	}
	if address, _ := (StaticMap{MapURL: "https://example.invalid/{lat},{lon}"}).mapFor(got); address != "" {
		t.Errorf("a map: %s", address)
	}
}

// A redacted message has its kind, and its position is still known to the
// geofence, so neither filter is refused or blind after redaction.
func TestKindsAndGeofenceWorkAfterRedaction(t *testing.T) {
	out := newFakeServer(t)
	useConfig(t, Config{})
	steps := []ProcessingStep{
		{Redact: RedactStep{Enabled: true}},
		{Filter: FilterStep{Builtin: BuiltinFilter{Kinds: []string{"ACARS"}}, Geofence: geofence("inside", testCircle)},
			Send: delayedWebhook(out.URL, "")},
	}
	steps[1].Filter.Geofence.FilterOnFailure = true
	if err := checkOptions(Config{Steps: steps}); err != nil {
		t.Fatal(err)
	}
	s := newStore()
	defer s.close()
	m := at("N00001", 40, -75)
	m[ACARSProcessorPrefix+"Kind"] = kindACARS
	newPipeline(steps, s).process(APMessageQeueueItem{APMessage: m})
	onlyRequest(t, out)
}

// Annotating after a hash does not make the tracks take the made-up name for
// the aircraft's.
func TestTracksKeepTheNameAfterHashing(t *testing.T) {
	trackDB(t)
	s := newStore()
	defer s.close()
	p := newPipeline([]ProcessingStep{
		{Redact: RedactStep{Enabled: true, Identifiers: "hash", Salt: "made-up-salt-16-characters"}},
		{Annotate: AnnotateStep{Label: LabelAnnotator{Enabled: true}}},
	}, s)
	p.tracks = true
	p.process(APMessageQeueueItem{APMessage: fix("N00001", 0, 1, 2)})
	if code, _ := getTrack(t, "/api/tracks/N00001"); code != 200 {
		t.Errorf("no track under the tail code: %d", code)
	}
}

// A message the geofence could not place was not checked, so it does not skip
// later filters.
func TestGeofenceWithoutAPositionIsUnsure(t *testing.T) {
	f := FilterStep{Geofence: geofence("inside", testCircle)}
	m := message("", "N00001", "H1", "", "MADE UP")
	if _, filtered, sure, _ := f.run(nil, m, sightingOf(m)); filtered || sure {
		t.Errorf("filtered %v, sure %v", filtered, sure)
	}
	m = at("N00001", 40, -75)
	if _, filtered, sure, _ := f.run(nil, m, sightingOf(m)); filtered || !sure {
		t.Errorf("in the zone: filtered %v, sure %v", filtered, sure)
	}
}

// An identifier SelectedFields leaves out is still noted for redaction.
func TestDroppedRegistrationIsNoted(t *testing.T) {
	var noted []identity
	got := addFields(APMessage{seenKey: &noted}, aircraftDBFields{Registration: "N00001", TypeCode: "B738"},
		"AircraftDBAnnotator", []string{"AircraftDBAnnotator.TypeCode"})
	if _, kept := got["AircraftDBAnnotator.Registration"]; kept {
		t.Error("the registration was kept")
	}
	if !slices.ContainsFunc(noted, func(id identity) bool { return strings.EqualFold(id.tail, "N00001") }) {
		t.Errorf("not noted: %v", noted)
	}
}
