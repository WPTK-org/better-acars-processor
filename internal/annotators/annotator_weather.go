package annotators

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

const (
	weatherURL = "https://aviationweather.gov"
	// The API allows 100 requests a minute.
	weatherInterval = 600 * time.Millisecond
	// How long a report, or that there is none, is used again.
	weatherLifetime = 10 * time.Minute
)

type WeatherAnnotator struct {
	// Add the latest METAR, from aviationweather.gov, for the message's destination: the one it names itself, else the one of the ADSBdb route (only while no receiver is Public), else the destination among those the Airports annotator found in the text: the one at its place after labels such as ORIG/DEST, else the one marked as such, else the second of two, else the only one, and none when that cannot be told. The airport's ICAO code is sent there. Put this annotator in the same step as those, or a later one.
	Enabled bool `json:",omitempty" jsonschema:"required" default:"true"`
	// Also add the forecast (TAF).
	TAF bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Base URL, if not aviationweather.gov's.
	URL string `json:",omitempty" secret:"true" sendsto:"true"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a WeatherAnnotator) Info() core.ModuleInfo {
	return core.ModuleInfo{
		Block:     "Weather",
		Required:  []string{"Enabled"},
		Addresses: []core.TextSetting{{Name: "URL", Value: a.URL}},
		Fields:    []core.FieldSetting{{Name: "SelectedFields", Fields: a.SelectedFields}},
	}
}

func (a *WeatherAnnotator) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "URL", Value: &a.URL}}
}

func (a WeatherAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a WeatherAnnotator) Configured() bool {
	return a.Enabled
}

func (a WeatherAnnotator) GetDefaultFields() []string {
	return core.FieldNames(a.Name(), a.Samples()...)
}

type weatherFields struct {
	Station string
	// What named the airport: message, ADSBdb route or message text.
	Source         string
	METAR          string
	FlightCategory string
	TAF            string
}

func (a WeatherAnnotator) Samples() []any {
	return []any{weatherFields{}}
}

var (
	// The airport after these is where the flight is going, or is not. Three
	// letters are an IATA code.
	destinationMark = regexp.MustCompile(`(?::AA:|\bDEST(?:INATION)?\b[\s:/.=-]*)([A-Z]{3,4})\b`)
	elsewhereMark   = regexp.MustCompile(`(?::DA:|\b(?:ORIG(?:IN)?|DEP(?:ARTURE)?|FROM|ALTN|ALTERNATE)\b[\s:/.=-]*)([A-Z]{3,4})\b`)
	// Two or more labels in a row, such as ORIG/DEST or the heading of two
	// columns. The airports follow in the same order.
	routeLabels = regexp.MustCompile(`\b(?:(?:ORIG(?:IN)?|DEP(?:ARTURE)?|FROM|DEST(?:INATION)?|ARR(?:IVAL)?|ALTN|ALTERNATE)\b[\s/\\,&.:=>-]*){2,}`)
	// The destination's alternate, which is one label and not two.
	destinationAlternate = regexp.MustCompile(`^DEST(?:INATION)?[ .]+(?:ALTN|ALTERNATE)\b[\s:/.=-]*$`)
	// Words joined into one, such as ORG/DEST or TO/FROM.
	joinedWords = regexp.MustCompile(`[A-Z]+(?:(?: ?[/\\&>] ?|-)[A-Z]+)+`)
	routeLabel  = regexp.MustCompile(`^(?:ORIG(?:IN)?|DEP(?:ARTURE)?|FROM|DEST(?:INATION)?|ARR(?:IVAL)?|ALTN|ALTERNATE)$`)
)

// What separates labels and the airports under them.
func routeDelimiter(r rune) bool { return airportDelimiter(r) || strings.ContainsRune(`-\&>`, r) }

// namedAirport is the ICAO code of the airport a word after a label names, ""
// if it names none.
func namedAirport(table airportTable, word string) string {
	if a, ok := table.byICAO[word]; ok {
		return a.ICAO
	}
	if a := table.byIATA[word]; a.major && !slices.Contains(notIATA, word) && !slices.Contains(airportContext, word) {
		return a.ICAO
	}
	return ""
}

// unknownLabel tells whether a label is joined to a word that is neither a
// label nor an airport. That may name the other end of the route, so which
// airport belongs to which cannot be told.
func unknownLabel(table airportTable, text string) bool {
	for _, run := range joinedWords.FindAllString(text, -1) {
		words := strings.FieldsFunc(run, routeDelimiter)
		for i := 1; i < len(words); i++ {
			for _, pair := range [][2]string{{words[i-1], words[i]}, {words[i], words[i-1]}} {
				if routeLabel.MatchString(pair[0]) && !routeLabel.MatchString(pair[1]) && namedAirport(table, pair[1]) == "" {
					return true
				}
			}
		}
	}
	return false
}

// textDestination picks the destination among the airports found in the text,
// "" when it cannot be told.
func textDestination(table airportTable, text string, found []string) string {
	if unknownLabel(table, text) {
		return ""
	}
	// Labels in a row: the airport at the destination's place, or none.
	for _, at := range routeLabels.FindAllStringIndex(text, -1) {
		if destinationAlternate.MatchString(text[at[0]:at[1]]) {
			// Every airport listed after it is an alternate.
			for _, word := range strings.FieldsFunc(text[at[1]:], routeDelimiter) {
				alternate := namedAirport(table, word)
				if alternate == "" {
					break
				}
				found = slices.DeleteFunc(found, func(code string) bool { return code == alternate })
			}
			continue
		}
		labels := strings.FieldsFunc(text[at[0]:at[1]], routeDelimiter)
		place := slices.IndexFunc(labels, func(label string) bool {
			return strings.HasPrefix(label, "DEST") || strings.HasPrefix(label, "ARR")
		})
		if place < 0 {
			continue
		}
		codes := strings.FieldsFunc(text[at[1]:], routeDelimiter)
		if len(codes) <= place {
			return ""
		}
		var code string
		for _, word := range codes[:place+1] {
			// Anything else in between, and the places cannot be counted.
			if code = namedAirport(table, word); !slices.Contains(found, code) {
				return ""
			}
		}
		return code
	}
	for _, match := range destinationMark.FindAllStringSubmatch(text, -1) {
		if code := namedAirport(table, match[1]); code != "" {
			// One the Airports annotator did not take leaves the others
			// as places the flight is not going.
			if !slices.Contains(found, code) {
				return ""
			}
			return code
		}
	}
	for _, match := range elsewhereMark.FindAllStringSubmatch(text, -1) {
		elsewhere := namedAirport(table, match[1])
		found = slices.DeleteFunc(found, func(code string) bool { return code == elsewhere })
	}
	// A route names the origin first. Among more than two, any may be meant.
	if len(found) == 1 || len(found) == 2 {
		return found[len(found)-1]
	}
	return ""
}

// The Source of the weather at the destination of adsbdb's route.
const weatherFromADSBdb = "ADSBdb route"

// weatherFromRoute tells whether the weather fields of m may name the
// destination of a looked-up route. A SelectedFields can have removed what
// says so, and then they may whenever a route could have been used.
func weatherFromRoute(m core.APMessage) bool {
	if source, ok := m[WeatherAnnotator{}.Name()+".Source"]; ok {
		return source == weatherFromADSBdb
	}
	return !AnyPublicReceiverConfigured() && slices.ContainsFunc(AnnotateSteps(), func(step AnnotateStep) bool {
		return step.ADSBdb.Configured()
	})
}

// WeatherStation picks the airport to report on, and says what named it.
func WeatherStation(s *core.Store, m core.APMessage) (station, source string) {
	text := func(key string) string {
		s, _ := m[key].(string)
		return s
	}
	var mentioned string
	if found := text("AirportsAnnotator.ICAO"); found != "" {
		mentioned = textDestination(airports(s), text(core.ACARSProcessorPrefix+"MessageText"), strings.Split(found, ", "))
	}
	// A route that was looked up must not reach a public reader, and the
	// airport to report on would give its destination away.
	route := text("ADSBdbAnnotator.Route.Destination.ICAOCode")
	if AnyPublicReceiverConfigured() {
		route = ""
	}
	for _, from := range [][2]string{
		{text(core.ACARSProcessorPrefix + "DestinationAirport"), "message"},
		{route, weatherFromADSBdb},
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

// Ask gets the newest report of one kind, metar or taf, for a station.
func (a WeatherAnnotator) Ask(s *core.Store, kind, station string) (report weatherReport, err error) {
	base := a.URL
	if base == "" {
		base = weatherURL
	}
	address, err := serviceURL(base, "api", "data", kind)
	if err != nil {
		return report, err
	}
	req, err := core.NewRequest("GET", address, nil)
	if err != nil {
		return report, err
	}
	query := req.URL.Query()
	query.Set("ids", station)
	query.Set("format", "json")
	req.URL.RawQuery = query.Encode()
	pace := core.LimiterFor(s, base)
	_, err = core.Lookup{
		Req: req, Lifetime: weatherLifetime, NothingLifetime: weatherLifetime,
		Gate: func() error { return pace.Wait(weatherInterval, 0) },
	}.Get(s, func(body []byte) error {
		// A 204, with no body, means there is no report.
		if len(body) == 0 {
			return core.ErrNothing
		}
		var reports []weatherReport
		if err := json.Unmarshal(body, &reports); err != nil {
			return err
		}
		if len(reports) == 0 {
			return core.ErrNothing
		}
		report = reports[0]
		return nil
	})
	if err != nil {
		pace.Failed(err)
	}
	return report, err
}

func (a WeatherAnnotator) Annotate(s *core.Store, m core.APMessage) (core.APMessage, error) {
	station, source := WeatherStation(s, m)
	if station == "" {
		return m, nil
	}
	found := weatherFields{Station: station, Source: source}
	metar, err := a.Ask(s, "metar", station)
	found.METAR, found.FlightCategory = metar.Raw, metar.Category
	if a.TAF && err == nil {
		var taf weatherReport
		taf, err = a.Ask(s, "taf", station)
		found.TAF = taf.Forecast
	}
	err = core.QuietRateLimit(a.Name(), err)
	if found.METAR == "" && found.TAF == "" {
		return m, err
	}
	return AddFields(m, found, a.Name(), a.SelectedFields), err
}
