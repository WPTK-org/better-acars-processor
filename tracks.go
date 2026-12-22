package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jftuga/geodist"
	log "github.com/sirupsen/logrus"
)

const (
	// A fix that needs more than this from the one before is left out, after
	// allowing for how roughly some positions are given.
	maxTrackKnots     = 700
	trackSlackNm      = 5
	trackLegGap       = time.Hour
	trackExportPoints = 10000
)

// TrackPoint is one position of an aircraft, kept with HTTPServer.Tracks.
type TrackPoint struct {
	ID uint
	// The tail code, or else the ICAO address.
	Aircraft string `gorm:"size:16;index:idx_track_points_aircraft"`
	ICAO     string `gorm:"size:6;index:idx_track_points_icao"`
	// Milliseconds since 1970.
	At                  int64 `gorm:"index:idx_track_points_at"`
	Latitude, Longitude float64
	AltitudeFeet        *int
	Source              string `gorm:"size:32"`
}

// recordPosition keeps the message's position, if it says where its aircraft is.
func recordPosition(m APMessage) {
	point, ok := messagePosition(m)
	aircraft := aircraftKey(m)
	// What a ground station sends is not where it was said from.
	if !ok || aircraft == "" || GetAPMessageCommonFieldAsString(m, "From") == fromTower {
		return
	}
	fix := TrackPoint{
		Aircraft: aircraft, ICAO: strings.ToUpper(GetAPMessageCommonFieldAsString(m, "ICAO")),
		At: GetAPMessageCommonFieldAsInt64(m, "UnixTimestampMs"), Latitude: point.Lat, Longitude: point.Lon,
		Source: GetAPMessageCommonFieldAsString(m, "DecodedPositionSource"),
	}
	if fix.At == 0 {
		fix.At = time.Now().UnixMilli()
	}
	if fix.Source == "" {
		fix.Source = "ADS-B"
		// Barometric, which is what messages report too.
		if feet, ok := toFloat(m[ACARSProcessorPrefix+"AircraftBarometerAltitudeFeet"]); ok {
			fix.AltitudeFeet = new(int(feet))
		}
	} else if feet, ok := m[ACARSProcessorPrefix+"DecodedAltitudeFeet"].(int); ok {
		fix.AltitudeFeet = &feet
	}
	if err := db.Create(&fix).Error; err != nil {
		log.Warn(Attention("unable to keep a position: %v", err))
	}
}

// reachable reports whether an aircraft could have flown from a to b.
func reachable(a, b TrackPoint) bool {
	_, km := geodist.HaversineDistance(geodist.Coord{Lat: a.Latitude, Lon: a.Longitude}, geodist.Coord{Lat: b.Latitude, Lon: b.Longitude})
	hours := time.Duration((b.At - a.At) * int64(time.Millisecond)).Hours()
	return km/kmPerNauticalMile <= maxTrackKnots*hours+trackSlackNm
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

// trackSummary is one aircraft in the list of tracks.
type trackSummary struct {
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

// serveTracks lists the aircraft that have positions.
func serveTracks(w http.ResponseWriter, _ *http.Request) {
	list := []trackSummary{}
	err := db.Model(&TrackPoint{}).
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
	err := db.Where("aircraft = ? OR icao = ?", name, name).Order("at DESC, id DESC").Limit(trackExportPoints).Find(&fixes).Error
	if err == nil && len(fixes) == 0 {
		http.Error(w, "no positions for that aircraft", http.StatusNotFound)
		return
	}
	slices.Reverse(fixes)
	features := []trackFeature{}
	for _, leg := range trackLegs(fixes) {
		features = append(features, legFeature(name, leg))
	}
	writeTrackJSON(w, "application/geo+json", map[string]any{"type": "FeatureCollection", "features": features}, err)
}

func writeTrackJSON(w http.ResponseWriter, kind string, body any, err error) {
	if err != nil {
		log.Warn(Attention("unable to read positions: %v", err))
		http.Error(w, "unable to read positions", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", kind)
	_ = json.NewEncoder(w).Encode(body) // the client went away
}
