package annotators

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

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

// keySets are the sets of keys that annotateWith keeps, reused so that a message
// does not allocate one for each of its two hundred keys.
var keySets = sync.Pool{New: func() any { return map[string]struct{}{} }}

// annotateWith runs the modules that are configured, in order.
func annotateWith(modules []core.Annotator, s *core.Store, m core.APMessage, rows *[]core.TraceRow) core.APMessage {
	// The keys there are, taken once and grown as modules add to them.
	var have map[string]struct{}
	if rows != nil {
		have = keySets.Get().(map[string]struct{})
		defer func() {
			clear(have)
			keySets.Put(have)
		}()
		for key := range m {
			have[key] = struct{}{}
		}
	}
	for _, a := range modules {
		if !a.Configured() {
			continue
		}
		began := time.Now()
		nm, err := a.Annotate(s, m)
		if err != nil {
			log.Warn(core.Attention(fmt.Sprintf("%s: %s", a.Name(), err)))
		}
		m = core.MergeAPMessages(m, nm)
		if rows != nil {
			row := addedRow(a.Name(), began, have, m)
			if err != nil {
				// An outage is not the same as nothing to add.
				row.Result, row.Detail = core.ResultFailed, core.CleanRemoteText(err.Error())
			}
			*rows = append(*rows, row)
		}
	}
	return m
}

// addedRow is the trace row of an annotator that has left m. have holds the
// keys there were before it, and gets the new ones.
// shortcut: a field that was there already and changed is not seen, only new
// keys (MergeAPMessages overwrites, so a module that rewrites a field reports
// nothing); compare values if a row must show it.
func addedRow(module string, began time.Time, have map[string]struct{}, m core.APMessage) core.TraceRow {
	ms := float64(time.Since(began).Microseconds()) / 1000
	row := core.TraceRow{Kind: core.KindAnnotate, Module: module, Result: core.ResultNothing, Ms: &ms}
	var added []string
	// Nothing was added, which most modules most of the time do not, when the
	// count is the same: keys are only added.
	if len(m) != len(have) {
		for key := range m {
			if _, had := have[key]; !had {
				have[key] = struct{}{}
				added = append(added, key)
			}
		}
		slices.Sort(added)
	}
	for _, key := range added {
		value := core.AsText(m[key])
		row.Fields = append(row.Fields, [2]string{key, core.CleanRemoteText(value)})
		// From the whole value: a link cut short goes nowhere.
		if strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://") {
			if link, ok := core.CleanRemoteLink(value); ok {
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
