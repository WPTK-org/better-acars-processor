package main

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jftuga/geodist"
)

// The values of Geofence.Mode. Unset is inside.
const (
	zoneInside  = "inside"
	zoneOutside = "outside"
	zoneEnter   = "enter"
	zoneExit    = "exit"
)

// How long an aircraft's zones are remembered after its last position, for
// enter and exit.
const zoneMemoryFor = time.Hour

// GeofenceFilter passes messages by where their aircraft is. The position is the
// one decoded from the message, unless a ground station sent it, or else the one
// an earlier ADS-B annotator gave.
type GeofenceFilter struct {
	// The places.
	Zones []GeofenceZone `json:",omitempty"`
	// inside passes messages from in any zone, outside those from in none. enter and exit pass only the message with which an aircraft is first seen in, or first seen out of, a zone it was on the other side of.
	Mode string `json:",omitempty" jsonschema:"enum=inside,enum=outside,enum=enter,enum=exit" default:"inside"`
	// Whether or not to filter a message without a position under inside and outside. By default it is not filtered. enter and exit always filter it: it is no crossing.
	FilterOnFailure bool `json:",omitempty" default:"false"`

	memory *zoneMemory
}

// GeofenceZone is a circle (Center and RadiusNm) or a polygon.
type GeofenceZone struct {
	// Used in the log.
	Name string `jsonschema:"required,example=home"`
	// The middle of a circle, as LAT,LON.
	Center string `json:",omitempty"`
	// The circle's radius in nautical miles.
	RadiusNm float64 `json:",omitempty" jsonschema:"example=25"`
	// The corners of a polygon, in order, each as LAT,LON. An edge goes the short way round, so one from longitude 179 to -179 crosses the antimeridian. An edge that would span 180 degrees or more needs a corner along it.
	Polygon []string `json:",omitempty"`
}

func (f GeofenceFilter) Name() string {
	return reflect.TypeOf(f).Name()
}

func (f GeofenceFilter) Configured() bool {
	return len(f.Zones) > 0
}

func (f GeofenceFilter) info() moduleInfo {
	info := moduleInfo{block: "Geofence", required: []string{"Zones"}}
	fail := func(format string, args ...any) {
		info.problems = append(info.problems, fmt.Errorf("Geofence: "+format, args...))
	}
	if !slices.Contains([]string{"", zoneInside, zoneOutside, zoneEnter, zoneExit}, f.Mode) {
		fail("Mode %q is not inside, outside, enter or exit", f.Mode)
	}
	names := map[string]bool{}
	for i, zone := range f.Zones {
		switch {
		case zone.Name == "":
			fail("zone %d has no Name", i+1)
		case names[zone.Name]:
			fail("zone %q is there twice", zone.Name)
		case (zone.Center != "" || zone.RadiusNm != 0) && len(zone.Polygon) > 0:
			fail("zone %q: give a circle or a Polygon, not both", zone.Name)
		case len(zone.Polygon) > 0:
			if len(zone.Polygon) < 3 {
				fail("zone %q: a Polygon needs at least three corners", zone.Name)
			} else if points, err := corners(zone.Polygon); err != nil {
				fail("zone %q: a corner is not in the format 'LAT,LON'", zone.Name)
			} else if halfRound(points) {
				fail("zone %q: an edge spans 180 degrees of longitude or more, which does not say which way it goes: add a corner along it", zone.Name)
			}
		case zone.Center == "":
			fail("zone %q has neither Center nor Polygon", zone.Name)
		case !(zone.RadiusNm > 0):
			fail("zone %q: RadiusNm must be above 0", zone.Name)
		default:
			if _, err := parseLatLon(zone.Center); err != nil {
				fail("zone %q: Center is not in the format 'LAT,LON'", zone.Name)
			}
		}
		names[zone.Name] = true
	}
	return info
}

func corners(texts []string) (points []geodist.Coord, err error) {
	for _, text := range texts {
		point, err := parseLatLon(text)
		if err != nil {
			return nil, err
		}
		points = append(points, point)
	}
	return points, nil
}

// halfRound reports whether an edge of the polygon has no short way round.
func halfRound(points []geodist.Coord) bool {
	last := points[len(points)-1]
	for _, corner := range points {
		span := math.Abs(corner.Lon - last.Lon)
		if span == 180 || span == 360 {
			return true
		}
		last = corner
	}
	return false
}

// contains reports whether the point is in the zone, which info has checked.
func (z GeofenceZone) contains(point geodist.Coord) bool {
	if len(z.Polygon) == 0 {
		center, err := parseLatLon(z.Center)
		_, km := geodist.HaversineDistance(center, point)
		return err == nil && km <= z.RadiusNm*kmPerNauticalMile
	}
	points, err := corners(z.Polygon)
	if err != nil || len(points) == 0 {
		return false
	}
	// Count the edges a line due north of the point crosses. Longitudes are
	// taken from the point's, so that a zone may span the antimeridian. Edges
	// are straight lines of latitude and longitude, not great circles.
	inside := false
	last := points[len(points)-1]
	for _, corner := range points {
		from, to := math.Remainder(last.Lon-point.Lon, 360), math.Remainder(corner.Lon-point.Lon, 360)
		if (from > 0) != (to > 0) && math.Abs(from-to) < 180 &&
			last.Lat+(corner.Lat-last.Lat)*from/(from-to) > point.Lat {
			inside = !inside
		}
		last = corner
	}
	return inside
}

func (f GeofenceFilter) Filter(_ *store, m APMessage) (filtered bool, reason string, err error) {
	return f.filterSighting(sightingOf(m))
}

func (f GeofenceFilter) filterSighting(seen sighting) (filtered bool, reason string, err error) {
	crossing := f.Mode == zoneEnter || f.Mode == zoneExit
	at := seen.position()
	if at == nil {
		if crossing {
			return true, "no position", nil
		}
		// Not an error: most messages have no position.
		return f.FilterOnFailure, "no position", nil
	}
	point := geodist.Coord{Lat: at.Latitude, Lon: at.Longitude}
	var in []string
	for _, zone := range f.Zones {
		if zone.contains(point) {
			in = append(in, zone.Name)
		}
	}
	if !crossing {
		return (len(in) == 0) != (f.Mode == zoneOutside), strings.Join(in, ","), nil
	}
	aircraft := seen.aircraft()
	if aircraft == "" || f.memory == nil {
		return true, "aircraft unknown", nil
	}
	before, known, older := f.memory.swap(aircraft, in, seen.at)
	if older {
		return true, "older than the last position", nil
	}
	from, to := before, in
	if f.Mode == zoneEnter {
		from, to = in, before
	}
	var crossed []string
	for _, name := range from {
		if known && !slices.Contains(to, name) {
			crossed = append(crossed, name)
		}
	}
	return len(crossed) == 0, strings.Join(crossed, ","), nil
}

// zoneMemory holds the zones each aircraft was last seen in.
type zoneMemory struct {
	mu    sync.Mutex
	seen  map[string]zoneSighting
	swept time.Time
	now   func() time.Time
}

type zoneSighting struct {
	zones []string
	// When it was remembered, and when its message was received.
	at   time.Time
	said int64
}

func newZoneMemory() *zoneMemory {
	return &zoneMemory{seen: map[string]zoneSighting{}, now: func() time.Time { return filterNow() }}
}

// swap remembers the aircraft's zones and returns those it was in before, if it
// was seen. A message received before the last one seen, such as one from a
// backlog, is older and changes nothing. said is 0 for a message without a time.
func (z *zoneMemory) swap(aircraft string, zones []string, said int64) (before []string, known, older bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	now := z.now()
	if now.Sub(z.swept).Abs() >= zoneMemoryFor {
		for k, s := range z.seen {
			if now.Sub(s.at).Abs() >= zoneMemoryFor {
				delete(z.seen, k)
			}
		}
		z.swept = now
	}
	last, ok := z.seen[aircraft]
	ok = ok && now.Sub(last.at).Abs() < zoneMemoryFor
	if ok && said != 0 && said < last.said {
		return nil, false, true
	}
	z.seen[aircraft] = zoneSighting{zones: zones, at: now, said: said}
	if !ok {
		return nil, false, false
	}
	return last.zones, true, false
}
