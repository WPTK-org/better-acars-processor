package main

import (
	"strings"
	"testing"
	"time"
)

// Made-up places: a circle of 10 NM and a square around 40,-75.
var (
	testCircle = GeofenceZone{Name: "field", Center: "40,-75", RadiusNm: 10}
	testSquare = GeofenceZone{Name: "box", Polygon: []string{"41,-76", "41,-74", "39,-74", "39,-76"}}
	// Crosses the antimeridian.
	testPacific = GeofenceZone{Name: "pacific", Polygon: []string{"1,179", "1,-179", "-1,-179", "-1,179"}}
)

func geofence(mode string, zones ...GeofenceZone) GeofenceFilter {
	return GeofenceFilter{Mode: mode, Zones: zones, memory: newZoneMemory()}
}

// at is a made-up message with a decoded position.
func at(tail string, latitude, longitude float64) APMessage {
	m := message("", tail, "H1", "", "MADE UP")
	addPosition(m, newPosition(latitude, longitude, "test"))
	return m
}

func TestGeofenceInsideOutside(t *testing.T) {
	adsb := APMessage{ACARSProcessorPrefix + "AircraftLatitude": 40.0, ACARSProcessorPrefix + "AircraftLongitude": -75.0}
	none := message("", "N00001", "H1", "", "MADE UP")
	strict := geofence("outside", testCircle)
	strict.FilterOnFailure = true
	for name, test := range map[string]struct {
		f        GeofenceFilter
		m        APMessage
		filtered bool
	}{
		"in the circle":              {geofence("", testCircle), at("", 40.1, -75), false},
		"out of the circle":          {geofence("inside", testCircle), at("", 40.3, -75), true},
		"outside wants out":          {geofence("outside", testCircle), at("", 40.3, -75), false},
		"outside has in":             {geofence("outside", testCircle), at("", 40.1, -75), true},
		"in a polygon":               {geofence("inside", testSquare), at("", 40.9, -75.9), false},
		"out of a polygon":           {geofence("inside", testSquare), at("", 40, -73.9), true},
		"either zone":                {geofence("inside", testCircle, testSquare), at("", 40.9, -75), false},
		"across the antimeridian":    {geofence("inside", testPacific), at("", 0.5, -179.5), false},
		"far side of the world":      {geofence("inside", testPacific), at("", 0.5, 0.5), true},
		"position from ADS-B":        {geofence("inside", testCircle), adsb, false},
		"no position, inside":        {geofence("inside", testCircle), none, false},
		"no position is not outside": {geofence("outside", testCircle), none, false},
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
	enter, exit := geofence("enter", testCircle, testSquare), geofence("exit", testCircle, testSquare)
	enter.memory.now = func() time.Time { return now }
	exit.memory.now = enter.memory.now
	for i, step := range []struct {
		after       time.Duration
		m           APMessage
		enter, exit bool
		zone        string
	}{
		// The first position of an aircraft is no crossing.
		{0, at("N00001", 42, -75), false, false, ""},
		{time.Minute, at("N00001", 40.9, -75), true, false, "box"},
		{time.Minute, message("", "N00001", "H1", "", "MADE UP"), false, false, ""},
		{time.Minute, at("N00002", 40, -75), false, false, ""},
		{time.Minute, at("N00001", 40, -75), true, false, "field"},
		{time.Minute, at("N00001", 40.9, -75), false, true, "field"},
		{time.Minute, at("N00001", 42, -75), false, true, "box"},
		{time.Minute, at("", 40, -75), false, false, ""},
		// Forgotten by then.
		{2 * zoneMemoryFor, at("N00001", 40, -75), false, false, ""},
	} {
		now = now.Add(step.after)
		for _, f := range []struct {
			GeofenceFilter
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

// A message older than the last one seen for its aircraft moves it nowhere.
func TestGeofenceOlderMessage(t *testing.T) {
	f := geofence("enter", testCircle)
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
		if filtered, reason, _ := f.Filter(nil, fix("N00001", step.seconds, step.latitude, -75)); filtered == step.passes {
			t.Errorf("step %d: filtered = %t (%s)", i, filtered, reason)
		}
	}
}

func TestCheckGeofence(t *testing.T) {
	good := GeofenceFilter{Mode: "enter", Zones: []GeofenceZone{testCircle, testSquare}}
	if problems := good.info().problems; len(problems) != 0 {
		t.Error(problems)
	}
	for name, test := range map[string]struct {
		f    GeofenceFilter
		want string
	}{
		"mode":        {GeofenceFilter{Mode: "near", Zones: []GeofenceZone{testCircle}}, "Mode"},
		"no name":     {GeofenceFilter{Zones: []GeofenceZone{{Center: "1,1", RadiusNm: 1}}}, "Name"},
		"same name":   {GeofenceFilter{Zones: []GeofenceZone{testCircle, testCircle}}, "twice"},
		"neither":     {GeofenceFilter{Zones: []GeofenceZone{{Name: "a"}}}, "Center"},
		"both":        {GeofenceFilter{Zones: []GeofenceZone{{Name: "a", Center: "1,1", RadiusNm: 1, Polygon: testSquare.Polygon}}}, "not both"},
		"no radius":   {GeofenceFilter{Zones: []GeofenceZone{{Name: "a", Center: "1,1"}}}, "RadiusNm"},
		"bad centre":  {GeofenceFilter{Zones: []GeofenceZone{{Name: "a", Center: "91,1", RadiusNm: 1}}}, "LAT,LON"},
		"two corners": {GeofenceFilter{Zones: []GeofenceZone{{Name: "a", Polygon: []string{"1,1", "2,2"}}}}, "three"},
		"half round":  {GeofenceFilter{Zones: []GeofenceZone{{Name: "a", Polygon: []string{"1,-90", "1,90", "-1,0"}}}}, "180"},
		"all round":   {GeofenceFilter{Zones: []GeofenceZone{{Name: "a", Polygon: []string{"1,-180", "1,180", "-1,0"}}}}, "180"},
		"bad corner":  {GeofenceFilter{Zones: []GeofenceZone{{Name: "a", Polygon: []string{"1,1", "2,2", "x"}}}}, "LAT,LON"},
	} {
		problems := test.f.info().problems
		if len(problems) != 1 || !strings.Contains(problems[0].Error(), test.want) {
			t.Errorf("%s: %v, want one about %s", name, problems, test.want)
		}
	}
}
