package main

import "math"

// Position is where a message says its aircraft is.
type Position struct {
	Latitude, Longitude float64
	// nil when the message does not say.
	AltitudeFeet *int
	// What it was read from, such as "ADS-C" or "label 18".
	Source string
}

var positionFieldNames = []string{"DecodedLatitude", "DecodedLongitude", "DecodedAltitudeFeet", "DecodedPositionSource"}

// newPosition is nil for coordinates that are no place, and for 0,0, which is
// how a missing position reads.
func newPosition(latitude, longitude float64, source string) *Position {
	// Written so that NaN is out of range too.
	if !(math.Abs(latitude) <= 90 && math.Abs(longitude) <= 180) || latitude == 0 && longitude == 0 {
		return nil
	}
	return &Position{Latitude: latitude, Longitude: longitude, Source: source}
}

// addPosition adds the position's fields, and none without one.
func addPosition(m APMessage, p *Position) {
	if p == nil {
		return
	}
	m[ACARSProcessorPrefix+"DecodedLatitude"] = p.Latitude
	m[ACARSProcessorPrefix+"DecodedLongitude"] = p.Longitude
	m[ACARSProcessorPrefix+"DecodedPositionSource"] = p.Source
	if p.AltitudeFeet != nil {
		m[ACARSProcessorPrefix+"DecodedAltitudeFeet"] = *p.AltitudeFeet
	}
}

// examplePosition has every field, for the lists of fields a message can have.
var examplePosition = &Position{AltitudeFeet: new(int)}
