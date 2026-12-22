package app

import (
	"cmp"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/jftuga/geodist"
	log "github.com/sirupsen/logrus"
)

const (
	// A fix that needs more than this from the one before is left out, after
	// allowing for how roughly some positions are given.
	maxTrackKnots = 700
	trackSlackNm  = 5
	trackLegGap   = time.Hour
	// The most positions one request reads, as anyone who reaches the server
	// can make one.
	trackExportPoints = 10000
	TrackListPoints   = 50000
	// How old a message may be for an annotator's position to go with it.
	adsbMaxAge = 5 * time.Minute
)

// TrackPoint is one position of an aircraft, kept with HTTPServer.Tracks.
type TrackPoint struct {
	ID uint
	// The tail code, or else the ICAO address.
	Aircraft string `gorm:"size:16;index:idx_track_points_aircraft,priority:1"`
	ICAO     string `gorm:"size:6;index:idx_track_points_icao,priority:1"`
	// Milliseconds since 1970. Each index gives the newest without a sort.
	At                  int64 `gorm:"index:idx_track_points_at;index:idx_track_points_aircraft,priority:2;index:idx_track_points_icao,priority:2"`
	Latitude, Longitude float64
	AltitudeFeet        *int
	Source              string `gorm:"size:32"`
}

// RecordPosition keeps the position, if the message says where its aircraft is.
func RecordPosition(seen core.Sighting) {
	p, aircraft := seen.Position(), seen.Aircraft()
	if p == nil || aircraft == "" {
		return
	}
	at := seen.At
	if at == 0 {
		at = time.Now().UnixMilli()
	}
	// An annotator says where the aircraft is now, which is not where an old
	// message, from a backlog or tried again, was said from.
	if p.Source == core.SourceADSB && time.Since(time.UnixMilli(at)) > adsbMaxAge {
		return
	}
	// A message processed again is kept once.
	var kept int64
	if err := core.DB.Model(&TrackPoint{}).Where("aircraft = ? AND at = ? AND source = ?", aircraft, at, p.Source).Count(&kept).Error; err != nil {
		log.Warn(core.Attention("unable to read positions: %v", err))
		return
	}
	if kept > 0 {
		return
	}
	fix := TrackPoint{
		Aircraft: aircraft, ICAO: strings.ToUpper(seen.ICAO),
		At: at, Latitude: p.Latitude, Longitude: p.Longitude, AltitudeFeet: p.AltitudeFeet, Source: p.Source,
	}
	if err := core.DB.Create(&fix).Error; err != nil {
		log.Warn(core.Attention("unable to keep a position: %v", err))
	}
}

// reachable reports whether an aircraft could have flown from a to b.
func reachable(a, b TrackPoint) bool {
	_, km := geodist.HaversineDistance(geodist.Coord{Lat: a.Latitude, Lon: a.Longitude}, geodist.Coord{Lat: b.Latitude, Lon: b.Longitude})
	hours := time.Duration((b.At - a.At) * int64(time.Millisecond)).Hours()
	return km/core.KmPerNauticalMile <= maxTrackKnots*hours+trackSlackNm
}

// trackLegs splits fixes, oldest first, where the aircraft was not heard for
// trackLegGap, and leaves out repeats and jumps it could not have flown.
func trackLegs(fixes []TrackPoint) (legs [][]TrackPoint) {
	var leg []TrackPoint
	for i, fix := range fixes {
		if len(leg) > 0 {
			last := leg[len(leg)-1]
			switch {
			case time.Duration(fix.At-last.At)*time.Millisecond > trackLegGap:
				legs, leg = append(legs, leg), nil
			case fix.At == last.At && fix.Latitude == last.Latitude && fix.Longitude == last.Longitude:
				continue
			case !reachable(last, fix):
				// The first fix of a leg may be the wrong one: it goes if the
				// next agrees with this one and not with it.
				if len(leg) > 1 || i+1 == len(fixes) || !reachable(fix, fixes[i+1]) || reachable(last, fixes[i+1]) {
					continue
				}
				leg = nil
			}
		}
		leg = append(leg, fix)
	}
	if len(leg) > 0 {
		legs = append(legs, leg)
	}
	return legs
}

// cutAtAntimeridian splits a leg where it crosses the antimeridian, ending one
// part and starting the next on it, as GeoJSON wants. The two points there are
// worked out from the fixes on each side.
func cutAtAntimeridian(leg []TrackPoint) (parts [][]TrackPoint) {
	part := []TrackPoint{leg[0]}
	for _, fix := range leg[1:] {
		last := part[len(part)-1]
		if math.Abs(fix.Longitude-last.Longitude) > 180 {
			side := math.Copysign(180, last.Longitude)
			share := 0.0
			if span := math.Remainder(fix.Longitude-last.Longitude, 360); span != 0 {
				share = (side - last.Longitude) / span
			}
			edge := TrackPoint{
				At:       last.At + int64(share*float64(fix.At-last.At)),
				Latitude: last.Latitude + share*(fix.Latitude-last.Latitude), Longitude: side,
				Source: "interpolated",
			}
			parts = append(parts, append(part, edge))
			edge.Longitude = -side
			part = []TrackPoint{edge}
		}
		part = append(part, fix)
	}
	return append(parts, part)
}

// TrackSummary is one aircraft in the list of tracks.
type TrackSummary struct {
	Aircraft  string `json:"aircraft"`
	Positions int    `json:"positions"`
	// Milliseconds since 1970.
	First int64 `json:"firstMs"`
	Last  int64 `json:"lastMs"`
}

type trackFeature struct {
	Type       string         `json:"type"`
	Geometry   map[string]any `json:"geometry"`
	Properties map[string]any `json:"properties"`
}

// legFeature is a leg as GeoJSON: a LineString, or a Point for a single fix.
func legFeature(aircraft string, leg []TrackPoint) trackFeature {
	var coordinates [][]float64
	var times, sources []string
	var altitudes []*int
	for _, fix := range leg {
		coordinates = append(coordinates, []float64{fix.Longitude, fix.Latitude})
		times = append(times, time.UnixMilli(fix.At).UTC().Format(time.RFC3339))
		sources = append(sources, fix.Source)
		altitudes = append(altitudes, fix.AltitudeFeet)
	}
	geometry := map[string]any{"type": "LineString", "coordinates": coordinates}
	if len(leg) == 1 {
		geometry = map[string]any{"type": "Point", "coordinates": coordinates[0]}
	}
	return trackFeature{"Feature", geometry, map[string]any{
		"aircraft": aircraft, "times": times, "altitudesFeet": altitudes, "sources": sources,
	}}
}

// serveTracks lists the aircraft among the newest trackListPoints positions,
// and counts those.
func serveTracks(w http.ResponseWriter, _ *http.Request) {
	list := []TrackSummary{}
	newest := core.DB.Model(&TrackPoint{}).Select("aircraft, at").Order("at DESC").Limit(TrackListPoints)
	err := core.DB.Table("(?) AS newest", newest).
		Select("aircraft, COUNT(*) AS positions, MIN(at) AS first, MAX(at) AS last").
		Group("aircraft").Order("aircraft").Scan(&list).Error
	writeTrackJSON(w, "application/json", list, err)
}

// serveTrack gives one aircraft's newest positions, by tail code or ICAO
// address, as GeoJSON.
func serveTrack(w http.ResponseWriter, r *http.Request) {
	name := strings.ToUpper(r.PathValue("aircraft"))
	var fixes []TrackPoint
	// shortcut: only the newest trackExportPoints; add a time range if anyone
	// keeps more of one aircraft.
	var err error
	// One query for each column, so that an index serves each.
	for _, column := range []string{"aircraft", "icao"} {
		var found []TrackPoint
		if err = core.DB.Where(column+" = ?", name).Order("at DESC, id DESC").Limit(trackExportPoints).Find(&found).Error; err != nil {
			break
		}
		fixes = append(fixes, found...)
	}
	if err == nil && len(fixes) == 0 {
		http.Error(w, "no positions for that aircraft", http.StatusNotFound)
		return
	}
	// Oldest first, and once what both found.
	slices.SortFunc(fixes, func(a, b TrackPoint) int { return cmp.Or(cmp.Compare(a.At, b.At), cmp.Compare(a.ID, b.ID)) })
	fixes = slices.CompactFunc(fixes, func(a, b TrackPoint) bool { return a.ID == b.ID })
	fixes = fixes[max(0, len(fixes)-trackExportPoints):]
	features := []trackFeature{}
	for _, leg := range trackLegs(fixes) {
		for _, part := range cutAtAntimeridian(leg) {
			features = append(features, legFeature(name, part))
		}
	}
	writeTrackJSON(w, "application/geo+json", map[string]any{"type": "FeatureCollection", "features": features}, err)
}

func writeTrackJSON(w http.ResponseWriter, kind string, body any, err error) {
	if err != nil {
		log.Warn(core.Attention("unable to read positions: %v", err))
		http.Error(w, "unable to read positions", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", kind)
	_ = json.NewEncoder(w).Encode(body) // the client went away
}
