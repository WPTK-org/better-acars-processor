package main

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"

	"github.com/jftuga/geodist"
	log "github.com/sirupsen/logrus"
)

const (
	FlightAwareRoot          = "https://flightaware.com/live/flight/"
	FlightAwarePhotos        = "https://www.flightaware.com/photos/aircraft/"
	WebhookUserAgent         = "github.com/WPTK-org/better-acars-processor"
	GoogleTranslateLink      = "https://translate.google.com/?sl=auto&tl=en&text=%s&op=translate"
	ACARSDramaTailNumberLink = "https://live.acarsdrama.com/tags/%s"
)

// altitude is a number of feet, or "ground" for an aircraft on the surface,
// which leaves it 0 and dropAbsent then removes it.
type altitude int64

func (a *altitude) UnmarshalJSON(b []byte) error {
	if string(b) == `"ground"` || string(b) == "null" {
		return nil
	}
	var feet float64
	if err := json.Unmarshal(b, &feet); err != nil {
		return err
	}
	*a = altitude(math.Round(feet))
	return nil
}

// dropAbsent removes the fields that FormatAsAPMessage made for values the
// service did not send, so that a missing number is not read as 0. source is
// the object the struct of type t was read from and prefix its key prefix.
func dropAbsent(m APMessage, t reflect.Type, prefix string, source map[string]json.RawMessage) {
	for i := range t.NumField() {
		field := t.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		value := string(source[name])
		ground := field.Type == reflect.TypeFor[altitude]() && value == `"ground"`
		if value != "" && value != "null" && !ground {
			continue
		}
		delete(m, prefix+"."+field.Name)
		if tag := field.Tag.Get("ap"); tag != "" {
			delete(m, ACARSProcessorPrefix+tag)
		}
	}
}

// AircraftPosition holds the fields both annotators derive from a position.
type AircraftPosition struct {
	AircraftGeolocation          string  `ap:"AircraftGeolocation"`
	AircraftGeolocationLatitude  float64 `ap:"AircraftLatitude"`
	AircraftGeolocationLongitude float64 `ap:"AircraftLongitude"`
	AircraftDistanceKm           float64 `ap:"AircraftDistanceKm"`
	AircraftDistanceMi           float64 `ap:"AircraftDistanceMi"`
	AircraftDistanceNm           float64 `ap:"AircraftDistanceNm"`
}

const kmPerNauticalMile = 1.852

// positionFields makes the position and distance fields of an annotator. There
// are none without a position (0,0 is how a missing one reads), and no distance
// ones without a usable reference.
func positionFields(annotator, reference string, lat, lon float64) (APMessage, error) {
	if lat == 0 && lon == 0 {
		return APMessage{}, nil
	}
	position := AircraftPosition{
		AircraftGeolocation:          fmt.Sprintf("%f,%f", lat, lon),
		AircraftGeolocationLatitude:  lat,
		AircraftGeolocationLongitude: lon,
	}
	var err error
	var origin geodist.Coord
	if reference != "" {
		origin, err = parseLatLon(reference)
	}
	haveDistance := reference != "" && err == nil
	if haveDistance {
		position.AircraftDistanceMi, position.AircraftDistanceKm, err =
			geodist.VincentyDistance(origin, geodist.Coord{Lat: lat, Lon: lon})
		haveDistance = err == nil
		position.AircraftDistanceNm = position.AircraftDistanceKm / kmPerNauticalMile
	}
	fields := FormatAsAPMessage(position, annotator)
	if !haveDistance {
		for _, name := range []string{"AircraftDistanceKm", "AircraftDistanceMi", "AircraftDistanceNm"} {
			delete(fields, annotator+"."+name)
			delete(fields, ACARSProcessorPrefix+name)
		}
	}
	if err != nil {
		err = fmt.Errorf("no distance: %w", err)
	}
	return fields, err
}

// checkReference checks an annotator's ReferenceGeolocation. Without one there
// are no distance fields.
func checkReference(annotator, reference string) error {
	if reference == "" {
		return nil
	}
	if _, err := parseLatLon(reference); err != nil {
		return fmt.Errorf("%s: %w", annotator, err)
	}
	return nil
}

// parseLatLon reads "LAT,LON".
func parseLatLon(s string) (c geodist.Coord, err error) {
	lat, lon, ok := strings.Cut(s, ",")
	if ok {
		c.Lat, err = strconv.ParseFloat(strings.TrimSpace(lat), 64)
		if err == nil {
			c.Lon, err = strconv.ParseFloat(strings.TrimSpace(lon), 64)
		}
	}
	// Written so that NaN is out of range too.
	if !ok || err != nil || !(math.Abs(c.Lat) <= 90 && math.Abs(c.Lon) <= 180) {
		return c, fmt.Errorf("ReferenceGeolocation %q is not in the format 'LAT,LON'", s)
	}
	return c, nil
}

// outboundID prepares a tail code or aircraft address from a message to be sent
// to an outside service. It returns "" for one that must not be sent: empty, or
// starting with ~, which marks an address that is not a real ICAO one. Escape
// the result when it goes into a URL.
func outboundID(id string) string {
	// Leading dots are padding in ACARS, and ".." would change a URL's path.
	id = strings.TrimLeft(strings.TrimSpace(id), ".")
	if strings.HasPrefix(id, "~") {
		return ""
	}
	return id
}

// The annotators, in the order they run. A new one is added here.
func (as *AnnotateStep) modules() []Annotator {
	return []Annotator{&as.ADSB, &as.Tar1090, &as.ADSBProviders, &as.Airline, &as.ADSBdb, &as.Airframes, &as.AircraftDB, &as.FAA, &as.Airports, &as.Weather, &as.GroundStation, &as.Label, &as.Watchlist, &as.LLM}
}

func (as AnnotateStep) Annotate(s *store, m APMessage) APMessage {
	for _, a := range as.modules() {
		if !a.Configured() {
			continue
		}
		nm, err := a.Annotate(s, m)
		if err != nil {
			log.Warn(Attention(fmt.Sprintf("%s: %s", a.Name(), err)))
		}
		m = MergeAPMessages(m, nm)
	}
	return m
}
