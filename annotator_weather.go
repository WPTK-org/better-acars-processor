package main

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	weatherURL = "https://aviationweather.gov"
	// The API allows 100 requests a minute.
	weatherInterval = 600 * time.Millisecond
	// How long a report, or that there is none, is used again.
	weatherLifetime = 10 * time.Minute
)

type WeatherAnnotator struct {
	// Add the latest METAR, from aviationweather.gov, for the message's destination: the one it names itself, else the one of the ADSBdb route (only while no receiver is Public), else the destination among those the Airports annotator found in the text: the one marked as such, else the second of two, else the only one. The airport's ICAO code is sent there. Put this annotator in the same step as those, or a later one.
	Enabled bool `json:",omitempty" jsonschema:"required" default:"true"`
	// Also add the forecast (TAF).
	TAF bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Base URL, if not aviationweather.gov's.
	URL string `json:",omitempty"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a WeatherAnnotator) info() moduleInfo {
	return moduleInfo{
		block:     "Weather",
		required:  []string{"Enabled"},
		addresses: []textSetting{{"URL", a.URL}},
		fields:    []fieldSetting{{"SelectedFields", a.SelectedFields}},
	}
}

func (a *WeatherAnnotator) secrets() []secretSetting {
	return []secretSetting{{"URL", &a.URL}}
}

func (a WeatherAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a WeatherAnnotator) Configured() bool {
	return a.Enabled
}

func (a WeatherAnnotator) GetDefaultFields() []string {
	return fieldNames(a.Name(), a.samples()...)
}

type weatherFields struct {
	Station string
	// What named the airport: message, ADSBdb route or message text.
	Source         string
	METAR          string
	FlightCategory string
	TAF            string
}

func (a WeatherAnnotator) samples() []any {
	return []any{weatherFields{}}
}

var (
	// The airport after these is where the flight is going, or is not.
	destinationMark = regexp.MustCompile(`(?::AA:|\bDEST(?:INATION)?\b[\s:/.=]*)([A-Z]{4})\b`)
	elsewhereMark   = regexp.MustCompile(`(?::DA:|\b(?:ORIG(?:IN)?|DEP(?:ARTURE)?|ALTN|ALTERNATE)\b[\s:/.=]*)([A-Z]{4})\b`)
)

// textDestination picks the destination among the airports found in the text,
// "" when it cannot be told.
func textDestination(text string, found []string) string {
	for _, match := range destinationMark.FindAllStringSubmatch(text, -1) {
		if slices.Contains(found, match[1]) {
			return match[1]
		}
	}
	for _, match := range elsewhereMark.FindAllStringSubmatch(text, -1) {
		found = slices.DeleteFunc(found, func(code string) bool { return code == match[1] })
	}
	// A route names the origin first. Among more than two, any may be meant.
	if len(found) == 1 || len(found) == 2 {
		return found[len(found)-1]
	}
	return ""
}

// weatherStation picks the airport to report on, and says what named it.
func weatherStation(m APMessage) (station, source string) {
	text := func(key string) string {
		s, _ := m[key].(string)
		return s
	}
	var mentioned string
	if found := text("AirportsAnnotator.ICAO"); found != "" {
		mentioned = textDestination(text(ACARSProcessorPrefix+"MessageText"), strings.Split(found, ", "))
	}
	// A route that was looked up must not reach a public reader, and the
	// airport to report on would give its destination away.
	route := text("ADSBdbAnnotator.Route.Destination.ICAOCode")
	if anyPublicReceiver(config) {
		route = ""
	}
	for _, from := range [][2]string{
		{text(ACARSProcessorPrefix + "DestinationAirport"), "message"},
		{route, "ADSBdb route"},
		{mentioned, "message text"},
	} {
		code := strings.ToUpper(strings.TrimSpace(from[0]))
		if len(code) == 4 && strings.Trim(code, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" {
			return code, from[1]
		}
	}
	return "", ""
}

type weatherReport struct {
	Raw      string `json:"rawOb"`
	Category string `json:"fltCat"`
	Forecast string `json:"rawTAF"`
}

// ask gets the newest report of one kind, metar or taf, for a station.
func (a WeatherAnnotator) ask(s *store, kind, station string) (report weatherReport, err error) {
	base := a.URL
	if base == "" {
		base = weatherURL
	}
	address, err := serviceURL(base, "api", "data", kind)
	if err != nil {
		return report, err
	}
	req, err := newRequest("GET", address, nil)
	if err != nil {
		return report, err
	}
	query := req.URL.Query()
	query.Set("ids", station)
	query.Set("format", "json")
	req.URL.RawQuery = query.Encode()
	pace := limiterFor(s, base)
	_, err = lookup{
		req: req, lifetime: weatherLifetime, nothingLifetime: weatherLifetime,
		gate: func() error { return pace.wait(weatherInterval, 0) },
	}.get(s, func(body []byte) error {
		// A 204, with no body, means there is no report.
		if len(body) == 0 {
			return errNothing
		}
		var reports []weatherReport
		if err := json.Unmarshal(body, &reports); err != nil {
			return err
		}
		if len(reports) == 0 {
			return errNothing
		}
		report = reports[0]
		return nil
	})
	if err != nil {
		pace.failed(err)
	}
	return report, err
}

func (a WeatherAnnotator) Annotate(s *store, m APMessage) (APMessage, error) {
	station, source := weatherStation(m)
	if station == "" {
		return m, nil
	}
	found := weatherFields{Station: station, Source: source}
	metar, err := a.ask(s, "metar", station)
	found.METAR, found.FlightCategory = metar.Raw, metar.Category
	if a.TAF && err == nil {
		var taf weatherReport
		taf, err = a.ask(s, "taf", station)
		found.TAF = taf.Forecast
	}
	err = quietRateLimit(a.Name(), err)
	if found.METAR == "" && found.TAF == "" {
		return m, err
	}
	return addFields(m, found, a.Name(), a.SelectedFields), err
}
