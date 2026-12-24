package filters_test

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestGeofenceInsideOutside(t *testing.T) {
	adsb := core.APMessage{core.ACARSProcessorPrefix + "AircraftLatitude": 40.0, core.ACARSProcessorPrefix + "AircraftLongitude": -75.0}
	none := testutil.Message("", "N00001", "H1", "", "MADE UP")
	strict := testutil.Geofence("outside", testutil.TestCircle)
	strict.FilterOnFailure = true
	for name, test := range map[string]struct {
		f        filters.GeofenceFilter
		m        core.APMessage
		filtered bool
	}{
		"in the circle":              {testutil.Geofence("", testutil.TestCircle), testutil.At("", 40.1, -75), false},
		"out of the circle":          {testutil.Geofence("inside", testutil.TestCircle), testutil.At("", 40.3, -75), true},
		"outside wants out":          {testutil.Geofence("outside", testutil.TestCircle), testutil.At("", 40.3, -75), false},
		"outside has in":             {testutil.Geofence("outside", testutil.TestCircle), testutil.At("", 40.1, -75), true},
		"in a polygon":               {testutil.Geofence("inside", testutil.TestSquare), testutil.At("", 40.9, -75.9), false},
		"out of a polygon":           {testutil.Geofence("inside", testutil.TestSquare), testutil.At("", 40, -73.9), true},
		"either zone":                {testutil.Geofence("inside", testutil.TestCircle, testutil.TestSquare), testutil.At("", 40.9, -75), false},
		"across the antimeridian":    {testutil.Geofence("inside", testutil.TestPacific), testutil.At("", 0.5, -179.5), false},
		"far side of the world":      {testutil.Geofence("inside", testutil.TestPacific), testutil.At("", 0.5, 0.5), true},
		"position from ADS-B":        {testutil.Geofence("inside", testutil.TestCircle), adsb, false},
		"no position, inside":        {testutil.Geofence("inside", testutil.TestCircle), none, false},
		"no position is not outside": {testutil.Geofence("outside", testutil.TestCircle), none, false},
		"no position, strict":        {strict, none, true},
	} {
		filtered, _, err := test.f.Filter(nil, test.m)
		if filtered != test.filtered || err != nil {
			t.Errorf("%s: filtered = %t, %v; want %t", name, filtered, err, test.filtered)
		}
	}
}

func TestGeofenceEnterExit(t *testing.T) {
	now := time.Unix(100000, 0)
	enter, exit := testutil.Geofence("enter", testutil.TestCircle, testutil.TestSquare), testutil.Geofence("exit", testutil.TestCircle, testutil.TestSquare)
	enter.Memory.Now = func() time.Time { return now }
	exit.Memory.Now = enter.Memory.Now
	for i, step := range []struct {
		after       time.Duration
		m           core.APMessage
		enter, exit bool
		zone        string
	}{
		// The first position of an aircraft is no crossing.
		{0, testutil.At("N00001", 42, -75), false, false, ""},
		{time.Minute, testutil.At("N00001", 40.9, -75), true, false, "box"},
		{time.Minute, testutil.Message("", "N00001", "H1", "", "MADE UP"), false, false, ""},
		{time.Minute, testutil.At("N00002", 40, -75), false, false, ""},
		{time.Minute, testutil.At("N00001", 40, -75), true, false, "field"},
		{time.Minute, testutil.At("N00001", 40.9, -75), false, true, "field"},
		{time.Minute, testutil.At("N00001", 42, -75), false, true, "box"},
		{time.Minute, testutil.At("", 40, -75), false, false, ""},
		// Forgotten by then.
		{2 * filters.ZoneMemoryFor, testutil.At("N00001", 40, -75), false, false, ""},
	} {
		now = now.Add(step.after)
		for _, f := range []struct {
			filters.GeofenceFilter
			passes bool
		}{{enter, step.enter}, {exit, step.exit}} {
			filtered, reason, _ := f.Filter(nil, step.m)
			if filtered == f.passes {
				t.Errorf("step %d %s: filtered = %t (%s)", i, f.Mode, filtered, reason)
			}
			if f.passes && !strings.Contains(reason, step.zone) {
				t.Errorf("step %d %s: reason %q does not name %s", i, f.Mode, reason, step.zone)
			}
		}
	}
}

// Workers share the memory of a step: an aircraft enters a zone once.
func TestGeofenceConcurrent(t *testing.T) {
	f := testutil.Geofence("enter", testutil.TestCircle)
	if filtered, _, err := f.Filter(nil, testutil.At("N00001", 42, -75)); !filtered || err != nil {
		t.Fatalf("outside: filtered = %t, %v", filtered, err)
	}
	var wg sync.WaitGroup
	var passed atomic.Int32
	for range 50 {
		wg.Go(func() {
			if filtered, _, err := f.Filter(nil, testutil.At("N00001", 40, -75)); !filtered && err == nil {
				passed.Add(1)
			}
		})
	}
	wg.Wait()
	if n := passed.Load(); n != 1 {
		t.Errorf("%d messages passed, want the first one inside", n)
	}
}

// A message older than the last one seen for its aircraft moves it nowhere.
func TestGeofenceOlderMessage(t *testing.T) {
	f := testutil.Geofence("enter", testutil.TestCircle)
	for i, step := range []struct {
		seconds  int
		latitude float64
		passes   bool
	}{
		{60, 42, false},
		{120, 40, true},
		// Said before the last one: the aircraft has not left.
		{90, 42, false},
		{180, 40, false},
		{240, 42, false},
		{300, 40, true},
	} {
		if filtered, reason, _ := f.Filter(nil, testutil.Fix("N00001", step.seconds, step.latitude, -75)); filtered == step.passes {
			t.Errorf("step %d: filtered = %t (%s)", i, filtered, reason)
		}
	}
}

func TestCheckGeofence(t *testing.T) {
	good := filters.GeofenceFilter{Mode: "enter", Zones: []filters.GeofenceZone{testutil.TestCircle, testutil.TestSquare}}
	if problems := good.Info().Problems; len(problems) != 0 {
		t.Error(problems)
	}
	// It crosses the antimeridian and touches the pole, and goes round nothing.
	wedge := filters.GeofenceFilter{Zones: []filters.GeofenceZone{{Name: "wedge", Polygon: []string{"70,170", "90,170", "90,-160", "70,-160"}}}}
	if problems := wedge.Info().Problems; len(problems) != 0 {
		t.Error(problems)
	}
	for name, test := range map[string]struct {
		f    filters.GeofenceFilter
		want string
	}{
		"mode":        {filters.GeofenceFilter{Mode: "near", Zones: []filters.GeofenceZone{testutil.TestCircle}}, "Mode"},
		"no name":     {filters.GeofenceFilter{Zones: []filters.GeofenceZone{{Center: "1,1", RadiusNm: 1}}}, "Name"},
		"same name":   {filters.GeofenceFilter{Zones: []filters.GeofenceZone{testutil.TestCircle, testutil.TestCircle}}, "twice"},
		"neither":     {filters.GeofenceFilter{Zones: []filters.GeofenceZone{{Name: "a"}}}, "Center"},
		"both":        {filters.GeofenceFilter{Zones: []filters.GeofenceZone{{Name: "a", Center: "1,1", RadiusNm: 1, Polygon: testutil.TestSquare.Polygon}}}, "not both"},
		"no radius":   {filters.GeofenceFilter{Zones: []filters.GeofenceZone{{Name: "a", Center: "1,1"}}}, "RadiusNm"},
		"bad centre":  {filters.GeofenceFilter{Zones: []filters.GeofenceZone{{Name: "a", Center: "91,1", RadiusNm: 1}}}, "LAT,LON"},
		"two corners": {filters.GeofenceFilter{Zones: []filters.GeofenceZone{{Name: "a", Polygon: []string{"1,1", "2,2"}}}}, "three"},
		"half round":  {filters.GeofenceFilter{Zones: []filters.GeofenceZone{{Name: "a", Polygon: []string{"1,-90", "1,90", "-1,0"}}}}, "180"},
		"all round":   {filters.GeofenceFilter{Zones: []filters.GeofenceZone{{Name: "a", Polygon: []string{"1,-180", "1,180", "-1,0"}}}}, "180"},
		// It has no inside: one side of it is a pole, and so is the other.
		"a pole":     {filters.GeofenceFilter{Zones: []filters.GeofenceZone{{Name: "a", Polygon: []string{"80,0", "80,120", "80,-120"}}}}, "round a pole"},
		"south pole": {filters.GeofenceFilter{Zones: []filters.GeofenceZone{{Name: "a", Polygon: []string{"-80,170", "-70,50", "-75,-60", "-80,-179"}}}}, "round a pole"},
		"bad corner": {filters.GeofenceFilter{Zones: []filters.GeofenceZone{{Name: "a", Polygon: []string{"1,1", "2,2", "x"}}}}, "LAT,LON"},
	} {
		problems := test.f.Info().Problems
		if len(problems) != 1 || !strings.Contains(problems[0].Error(), test.want) {
			t.Errorf("%s: %v, want one about %s", name, problems, test.want)
		}
	}
}
