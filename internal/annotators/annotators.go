package annotators

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/jftuga/geodist"
	log "github.com/sirupsen/logrus"
)

// Altitude is a number of feet, or "ground" for an aircraft on the surface,
// which leaves it 0 and dropAbsent then removes it.
type Altitude int64

func (a *Altitude) UnmarshalJSON(b []byte) error {
	if string(b) == `"ground"` || string(b) == "null" {
		return nil
	}
	var feet float64
	if err := json.Unmarshal(b, &feet); err != nil {
		return err
	}
	*a = Altitude(math.Round(feet))
	return nil
}

// dropAbsent removes the fields that FormatAsAPMessage made for values the
// service did not send, so that a missing number is not read as 0. source is
// the object the struct of type t was read from and prefix its key prefix.
func dropAbsent(m core.APMessage, t reflect.Type, prefix string, source map[string]json.RawMessage) {
	for i := range t.NumField() {
		field := t.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		value := string(source[name])
		ground := field.Type == reflect.TypeFor[Altitude]() && value == `"ground"`
		if value != "" && value != "null" && !ground {
			continue
		}
		delete(m, prefix+"."+field.Name)
		if tag := field.Tag.Get("ap"); tag != "" {
			delete(m, core.ACARSProcessorPrefix+tag)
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

// positionFields makes the position and distance fields of an annotator. There
// are none without a position (0,0 is how a missing one reads), and no distance
// ones without a usable reference.
func positionFields(annotator, reference string, lat, lon float64) (core.APMessage, error) {
	if lat == 0 && lon == 0 {
		return core.APMessage{}, nil
	}
	position := AircraftPosition{
		AircraftGeolocation:          fmt.Sprintf("%f,%f", lat, lon),
		AircraftGeolocationLatitude:  lat,
		AircraftGeolocationLongitude: lon,
	}
	var err error
	var origin geodist.Coord
	if reference != "" {
		origin, err = core.ParseLatLon(reference)
	}
	haveDistance := reference != "" && err == nil
	if haveDistance {
		position.AircraftDistanceMi, position.AircraftDistanceKm, err =
			geodist.VincentyDistance(origin, geodist.Coord{Lat: lat, Lon: lon})
		haveDistance = err == nil
		position.AircraftDistanceNm = position.AircraftDistanceKm / core.KmPerNauticalMile
	}
	fields := core.FormatAsAPMessage(position, annotator)
	if !haveDistance {
		for _, name := range []string{"AircraftDistanceKm", "AircraftDistanceMi", "AircraftDistanceNm"} {
			delete(fields, annotator+"."+name)
			delete(fields, core.ACARSProcessorPrefix+name)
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
	if _, err := core.ParseLatLon(reference); err != nil {
		return fmt.Errorf("%s: %w", annotator, err)
	}
	return nil
}

// The annotators, in the order they run. A new one is added here.
func (as *AnnotateStep) Modules() []core.Annotator {
	return []core.Annotator{&as.ADSB, &as.Tar1090, &as.ADSBProviders, &as.Airline, &as.ADSBdb, &as.Airframes, &as.AircraftDB, &as.FAA, &as.Airports, &as.Weather, &as.GroundStation, &as.Label, &as.Watchlist, &as.LLM}
}

func (as AnnotateStep) Annotate(s *core.Store, m core.APMessage) core.APMessage {
	return as.AnnotateTraced(s, m, nil)
}

// AnnotateTraced is Annotate, and adds a row to rows for each module that ran,
// with no step id. rows may be nil.
func (as AnnotateStep) AnnotateTraced(s *core.Store, m core.APMessage, rows *[]core.TraceRow) core.APMessage {
	return annotateWith(as.Modules(), s, m, rows)
}

// keySets are the values of the fields that annotateWith keeps, reused so that a
// message does not allocate a map for each of its two hundred keys.
var keySets = sync.Pool{New: func() any { return map[string]any{} }}

// annotateWith runs the modules that are configured, in order.
func annotateWith(modules []core.Annotator, s *core.Store, m core.APMessage, rows *[]core.TraceRow) core.APMessage {
	// The fields there are, taken once and updated as modules change them.
	var have map[string]any
	if rows != nil {
		have = keySets.Get().(map[string]any)
		defer func() {
			clear(have)
			keySets.Put(have)
		}()
		for key, value := range m {
			have[key] = value
		}
	}
	for _, a := range modules {
		if !a.Configured() {
			continue
		}
		began := time.Now()
		nm, err := a.Annotate(s, m)
		// The error may quote what a service said, so it is cleaned once, for the
		// log and the row.
		var failure string
		if err != nil {
			failure = core.CleanRemoteText(err.Error())
			level := log.WarnLevel
			if errors.Is(err, errNoListYet) {
				level = log.DebugLevel
			}
			log.StandardLogger().Log(level, core.Attention("%s: %s", a.Name(), failure))
		}
		m = core.MergeAPMessages(m, nm)
		if rows != nil {
			row := addedRow(a.Name(), began, have, m)
			if err != nil {
				// An outage is not the same as nothing to add.
				row.Result, row.Detail = core.ResultFailed, failure
			}
			*rows = append(*rows, row)
		}
	}
	return m
}

// addedRow is the trace row of an annotator that has left m. have holds the
// fields there were before it, and gets the new and changed ones. A field that
// was there already and was given another value counts as added too.
func addedRow(module string, began time.Time, have map[string]any, m core.APMessage) core.TraceRow {
	ms := float64(time.Since(began).Microseconds()) / 1000
	row := core.TraceRow{Kind: core.KindAnnotate, Module: module, Result: core.ResultNothing, Ms: &ms}
	var added []string
	for key, value := range m {
		if old, had := have[key]; !had || !sameValue(old, value) {
			have[key] = value
			added = append(added, key)
		}
	}
	slices.Sort(added)
	// A renamed field is carried under its old name too, for one release. The
	// row lists the name to use, and the old one only when it came by itself.
	var old map[string]bool
	for now, before := range core.RenamedFields {
		if slices.Contains(added, now) {
			if old == nil {
				old = map[string]bool{}
			}
			old[before] = true
		}
	}
	for _, key := range added {
		if old[key] {
			continue
		}
		value := core.AsText(m[key])
		row.Fields = append(row.Fields, [2]string{key, core.CleanRemoteText(value)})
		// From the whole value: a link cut short goes nowhere.
		if strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://") {
			// One that cleaning changed, or that holds a space, is not one address.
			// An address given under two names is one link.
			if link, ok := core.CleanRemoteLink(value); ok && link == value && !strings.ContainsFunc(value, unicode.IsSpace) && !slices.Contains(row.Links, link) {
				row.Links = append(row.Links, link)
			}
		}
	}
	if len(row.Fields) > 0 {
		row.Result = core.ResultAdded
	}
	return row
}

type AnnotateStep struct {
	// Look up geolocation, including distance from a reference point to aircraft, from a tar1090 instance (which can be self-hosted)
	Tar1090 Tar1090Annotator
	// 	// Look up geolocation, including distance from a reference point to aircraft, from ADSB-Exchange
	ADSB ADSBExchangeAnnotator
	// Look up the aircraft in your tar1090 and in free ADS-B services, in the order you list them.
	ADSBProviders ADSBProvidersAnnotator
	// Name the airline of a flight number and give the number in both forms.
	Airline AirlineAnnotator
	// Look up the aircraft and its flight's route at adsbdb.com.
	ADSBdb ADSBdbAnnotator
	// Look up the aircraft's type, airline, route and CPDLC instruction at Airframes.
	Airframes AirframesAnnotator
	// Look up the aircraft in the downloaded tar1090-db database.
	AircraftDB AircraftDBAnnotator
	// Look up US aircraft in the downloaded FAA aircraft registry.
	FAA FAAAnnotator
	// Name the airports the message text mentions.
	Airports AirportsAnnotator
	// Add the weather at the destination.
	Weather WeatherAnnotator
	// Name the ground station a VDL2 message was sent to, from your file.
	GroundStation GroundStationAnnotator
	// Say what a message's label is for.
	Label LabelAnnotator `json:",omitempty"`
	// Mark aircraft that are in a list such as plane-alert-db.
	Watchlist WatchlistAnnotator `json:",omitempty"`
	// Ask a language model to explain, translate, extract from or score the message. It runs after the other annotators.
	LLM LLMAnnotator
}

// AnnotateSteps is the Annotate of every step of the loaded config.
var AnnotateSteps = func() []AnnotateStep { return nil }

// AnyPublicReceiverConfigured tells whether a step of the loaded config sends
// to a receiver anyone can read.
var AnyPublicReceiverConfigured = func() bool { return false }

// sameValue tells whether two field values are the same, for values that may
// be maps or slices, which == cannot compare.
func sameValue(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if ta := reflect.TypeOf(a); ta == reflect.TypeOf(b) && ta.Comparable() {
		return a == b
	}
	return reflect.DeepEqual(a, b)
}
