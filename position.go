package main

import (
	"math"
	"strings"
)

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

// sighting is where a message puts its aircraft, which the geofence and the
// tracks go by. It is taken from all of the message's fields, before
// SelectedFields can remove any.
type sighting struct {
	tail, icao, from string
	// When the message was received, in milliseconds since 1970, 0 if it does
	// not say.
	at int64
	// What the message itself says, and what an ADS-B annotator said.
	decoded, adsb *Position
}

// The Source of an annotator's position.
const sourceADSB = "ADS-B"

func sightingOf(m APMessage) (s sighting) {
	s.read(m)
	return s
}

// read adds what m has. An annotator adds to a message, so it is read again
// after each one.
func (s *sighting) read(m APMessage) {
	for field, value := range map[string]*string{"TailCode": &s.tail, "ICAO": &s.icao, "From": &s.from} {
		if found := GetAPMessageCommonFieldAsString(m, field); found != "" {
			*value = found
		}
	}
	if at := GetAPMessageCommonFieldAsInt64(m, "UnixTimestampMs"); at != 0 {
		s.at = at
	}
	position := func(latitudeName, longitudeName, source string) *Position {
		latitude, latitudeOK := toFloat(m[ACARSProcessorPrefix+latitudeName])
		longitude, longitudeOK := toFloat(m[ACARSProcessorPrefix+longitudeName])
		if !latitudeOK || !longitudeOK {
			return nil
		}
		return newPosition(latitude, longitude, source)
	}
	// Only the message gives this one, so the first reading is the whole one:
	// SelectedFields may since have dropped the source or the altitude.
	if p := position("DecodedLatitude", "DecodedLongitude", GetAPMessageCommonFieldAsString(m, "DecodedPositionSource")); p != nil && s.decoded == nil {
		if feet, ok := m[ACARSProcessorPrefix+"DecodedAltitudeFeet"].(int); ok {
			p.AltitudeFeet = &feet
		}
		s.decoded = p
	}
	if p := position("AircraftLatitude", "AircraftLongitude", sourceADSB); p != nil {
		// Barometric, which is what messages report too.
		if feet, ok := toFloat(m[ACARSProcessorPrefix+"AircraftBarometerAltitudeFeet"]); ok {
			p.AltitudeFeet = new(int(feet))
		}
		s.adsb = p
	}
}

// aircraft names the aircraft by tail code, which both kinds of message carry,
// or else by ICAO address. "" when the message has neither.
func (s sighting) aircraft() string {
	if s.tail != "" {
		return strings.ToUpper(s.tail)
	}
	return strings.ToUpper(s.icao)
}

// position is where the aircraft is: what the message says, unless a ground
// station sent it, as that is not where it was said from; or else what ADS-B
// says. nil when neither does.
func (s sighting) position() *Position {
	if s.decoded != nil && s.from != fromTower {
		return s.decoded
	}
	return s.adsb
}

// examplePosition has every field, for the lists of fields a message can have.
var examplePosition = &Position{AltitudeFeet: new(int)}
