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
// one decoded from the message, or else the one an earlier ADS-B annotator gave.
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
	// The corners of a polygon, in order, each as LAT,LON.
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
			} else if _, err := corners(zone.Polygon); err != nil {
				fail("zone %q: a corner is not in the format 'LAT,LON'", zone.Name)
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

// messagePosition is the message's own position, or else an annotator's.
func messagePosition(m APMessage) (geodist.Coord, bool) {
	for _, names := range [][2]string{{"DecodedLatitude", "DecodedLongitude"}, {"AircraftLatitude", "AircraftLongitude"}} {
		latitude, latitudeOK := toFloat(m[ACARSProcessorPrefix+names[0]])
		longitude, longitudeOK := toFloat(m[ACARSProcessorPrefix+names[1]])
		if latitudeOK && longitudeOK && newPosition(latitude, longitude, "") != nil {
			return geodist.Coord{Lat: latitude, Lon: longitude}, true
		}
	}
	return geodist.Coord{}, false
}

func (f GeofenceFilter) Filter(m APMessage) (filtered bool, reason string, err error) {
	crossing := f.Mode == zoneEnter || f.Mode == zoneExit
	point, ok := messagePosition(m)
	if !ok {
		if crossing {
			return true, "no position", nil
		}
		// Not an error: most messages have no position.
		return f.FilterOnFailure, "no position", nil
	}
	var in []string
	for _, zone := range f.Zones {
		if zone.contains(point) {
			in = append(in, zone.Name)
		}
	}
	if !crossing {
		return (len(in) == 0) != (f.Mode == zoneOutside), strings.Join(in, ","), nil
	}
	aircraft := aircraftKey(m)
	if aircraft == "" || f.memory == nil {
		return true, "aircraft unknown", nil
	}
	before, known := f.memory.swap(aircraft, in)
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

// aircraftKey names the aircraft by tail code, which both kinds of message
// carry, or else by ICAO address. "" when the message has neither.
func aircraftKey(m APMessage) string {
	if tail := GetAPMessageCommonFieldAsString(m, "TailCode"); tail != "" {
		return strings.ToUpper(tail)
	}
	return strings.ToUpper(GetAPMessageCommonFieldAsString(m, "ICAO"))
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
	at    time.Time
}

func newZoneMemory() *zoneMemory {
	return &zoneMemory{seen: map[string]zoneSighting{}, now: func() time.Time { return filterNow() }}
}

// swap remembers the aircraft's zones and returns those it was in before, if it
// was seen.
func (z *zoneMemory) swap(aircraft string, zones []string) (before []string, known bool) {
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
	z.seen[aircraft] = zoneSighting{zones: zones, at: now}
	if !ok || now.Sub(last.at).Abs() >= zoneMemoryFor {
		return nil, false
	}
	return last.zones, true
}
