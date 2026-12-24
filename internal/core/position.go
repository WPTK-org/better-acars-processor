package core

import (
	"math"
	"strings"
	"time"
)

// PositionMaxAge is how old a position may be and still be taken for where its
// aircraft is.
const PositionMaxAge = 5 * time.Minute

// Position is where a message says its aircraft is.
type Position struct {
	Latitude, Longitude float64
	// nil when the message does not say.
	AltitudeFeet *int
	// The second of the UTC day it was observed in, nil when the message does not
	// say. There is no date, as some aircraft send one that is 1,024 weeks off.
	ObservedAt *int
	// What it was read from, such as "ADS-C" or "label 18".
	Source string
}

var PositionFieldNames = []string{"DecodedLatitude", "DecodedLongitude", "DecodedAltitudeFeet", "DecodedPositionSource"}

// NewPosition is nil for coordinates that are no place, and for 0,0, which is
// how a missing position reads.
func NewPosition(latitude, longitude float64, source string) *Position {
	// Written so that NaN is out of range too.
	if !(math.Abs(latitude) <= 90 && math.Abs(longitude) <= 180) || latitude == 0 && longitude == 0 {
		return nil
	}
	return &Position{Latitude: latitude, Longitude: longitude, Source: source}
}

// secondOfDay reads a time written in the form, nil for what is none.
func secondOfDay(form, text string) *int {
	at, err := time.Parse(form, text)
	if err != nil {
		return nil
	}
	return new(at.Hour()*3600 + at.Minute()*60 + at.Second())
}

// old reports whether the position was observed too long before the message was
// received, in seconds since 1970, to say where the aircraft was then. A time
// that is nearer ahead than behind is not that of the observation.
func (p *Position) old(received int64) bool {
	if p == nil || p.ObservedAt == nil || received == 0 {
		return false
	}
	age := (received%secondsPerDay - int64(*p.ObservedAt) + secondsPerDay) % secondsPerDay
	return age > int64(PositionMaxAge.Seconds()) && age < secondsPerDay/2
}

// AddPosition adds the position's fields, and none without one.
func AddPosition(m APMessage, p *Position) {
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

// Sighting is where a message puts its aircraft, which the geofence and the
// tracks go by. It is taken from all of the message's fields, before
// SelectedFields can remove any.
type Sighting struct {
	Tail, ICAO, from string
	// When the message was received, in milliseconds since 1970, 0 if it does
	// not say.
	At int64
	// What the message itself says, and what an ADS-B annotator said.
	Decoded, adsb *Position
}

// The Source of an annotator's position.
const SourceADSB = "ADS-B"

func SightingOf(m APMessage) (s Sighting) {
	s.Read(m)
	return s
}

// Read adds what m has. An annotator adds to a message, so it is read again
// after each one.
func (s *Sighting) Read(m APMessage) {
	for field, value := range map[string]*string{"TailCode": &s.Tail, "ICAO": &s.ICAO, "From": &s.from} {
		if found := GetAPMessageCommonFieldAsString(m, field); found != "" {
			*value = found
		}
	}
	if at := GetAPMessageCommonFieldAsInt64(m, "UnixTimestampMs"); at != 0 {
		s.At = at
	}
	position := func(latitudeName, longitudeName, source string) *Position {
		latitude, latitudeOK := ToFloat(m[ACARSProcessorPrefix+latitudeName])
		longitude, longitudeOK := ToFloat(m[ACARSProcessorPrefix+longitudeName])
		if !latitudeOK || !longitudeOK {
			return nil
		}
		return NewPosition(latitude, longitude, source)
	}
	// Only the message gives this one, so the first reading is the whole one:
	// SelectedFields may since have dropped the source or the altitude.
	if p := position("DecodedLatitude", "DecodedLongitude", GetAPMessageCommonFieldAsString(m, "DecodedPositionSource")); p != nil && s.Decoded == nil {
		if feet, ok := m[ACARSProcessorPrefix+"DecodedAltitudeFeet"].(int); ok {
			p.AltitudeFeet = &feet
		}
		s.Decoded = p
	}
	if p := position("AircraftLatitude", "AircraftLongitude", SourceADSB); p != nil {
		// Barometric, which is what messages report too.
		if feet, ok := ToFloat(m[ACARSProcessorPrefix+"AircraftBarometerAltitudeFeet"]); ok {
			p.AltitudeFeet = new(int(feet))
		}
		s.adsb = p
	}
}

// Aircraft names the aircraft by tail code, which both kinds of message carry,
// or else by ICAO address. "" when the message has neither.
func (s Sighting) Aircraft() string {
	if s.Tail != "" {
		return strings.ToUpper(s.Tail)
	}
	return strings.ToUpper(s.ICAO)
}

// Position is where the aircraft is: what the message says, unless a ground
// station sent it, as that is not where it was said from; or else what ADS-B
// says. nil when neither does.
func (s Sighting) Position() *Position {
	if s.Decoded != nil && s.from != FromGroundStation {
		return s.Decoded
	}
	return s.adsb
}

// examplePosition has every field, for the lists of fields a message can have.
var examplePosition = &Position{AltitudeFeet: new(int)}
