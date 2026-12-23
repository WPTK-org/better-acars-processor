package annotators

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

const (
	airframesURL = "https://api.airframes.io"
	// The pace until the service has said what it allows.
	AirframesInterval = time.Second
	// Aircraft change little; routes change at every turnaround.
	airframesAircraftLifetime = 24 * time.Hour
	airframesRouteLifetime    = 10 * time.Minute
	// How long before a CPDLC reply its instruction may have been sent, and how
	// far the receiver's clock and Airframes' may differ.
	airframesInstructionAge   = 5 * time.Minute
	airframesInstructionSlack = 5 * time.Second
	// The line Airframes asks to be credited with.
	AirframesCredit = "Data provided by Airframes.io and its community of feeders. https://airframes.io" //nolint:gosec // a credit line, not a credential
)

type AirframesAnnotator struct {
	// Add the aircraft's type and airline, the route of the message's flight number and, to a CPDLC reply from the aircraft, the ground instruction it answers, as Airframes knows them. The ICAO address or tail code is sent to it, with your key. Nothing it says is sent to a receiver marked Public, unless AllowPublicRepost is set, and the flight, its airline, its route and the instruction never are. See docs/THIRD_PARTY_DATA.md.
	Enabled bool `json:",omitempty" jsonschema:"required" default:"true"`
	// API key of your Airframes account.
	APIKey string `json:",omitempty" jsonschema:"required" default:"af_your_key" secret:"true"`
	// Also send the type and the aircraft's airline Airframes gave to receivers marked Public, never the flight, its airline, its route or a CPDLC instruction. Its terms require arrangement for some kinds of redistribution: ask them first.
	AllowPublicRepost bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Base URL, if not Airframes' own.
	URL string `json:",omitempty" secret:"true" sendsto:"true"`
	// Only provide these fields to future steps. The credit line is kept with any of them.
	SelectedFields []string
}

func (a AirframesAnnotator) Info() core.ModuleInfo {
	info := core.ModuleInfo{
		Block:     "Airframes",
		Required:  []string{"Enabled", "APIKey"},
		Addresses: []core.TextSetting{{Name: "URL", Value: a.URL}},
		Fields:    []core.FieldSetting{{Name: "SelectedFields", Fields: a.SelectedFields}},
	}
	if a.APIKey != "" && a.URL != "" && !strings.HasPrefix(a.URL, "file:") && SecureDownloadURL(a.URL) != nil {
		info.Problems = append(info.Problems, fmt.Errorf("%s: URL must be https://, as your key is sent to it", info.Block))
	}
	return info
}

func (a *AirframesAnnotator) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "APIKey", Value: &a.APIKey}, {Name: "URL", Value: &a.URL}}
}

func (a AirframesAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a AirframesAnnotator) Configured() bool {
	return a.Enabled && a.APIKey != ""
}

func (a AirframesAnnotator) GetDefaultFields() []string {
	return core.FieldNames(a.Name(), a.Samples()...)
}

type airframesFields struct {
	TypeCode     string
	Manufacturer string
	Model        string
	// The aircraft's, and the looked-up flight's, which differs for one flown
	// for another.
	Airline       string
	Flight        string
	FlightAirline string
	Origin        string
	Destination   string
	// The elements of the ground's CPDLC message that this reply answers, one to
	// a line, if Airframes heard it in the 5 minutes before.
	Instruction string
	Credit      string
}

func (a AirframesAnnotator) Samples() []any {
	return []any{airframesFields{}}
}

// AirframesPace is what the service last said about its limits.
type AirframesPace struct {
	lock     sync.Mutex
	Interval time.Duration
}

type AirframesKey struct{ Base string }

// rateWindows reads a header such as "minute;a=199;w=60, hour;q=5000;w=3600".
func rateWindows(header string) map[string]map[string]int {
	windows := map[string]map[string]int{}
	for _, window := range strings.Split(header, ",") {
		parts := strings.Split(strings.TrimSpace(window), ";")
		values := map[string]int{}
		for _, part := range parts[1:] {
			key, value, _ := strings.Cut(strings.TrimSpace(part), "=")
			if n, err := strconv.Atoi(value); err == nil && n >= 0 {
				values[key] = n
			}
		}
		windows[strings.Trim(parts[0], `" `)] = values
	}
	return windows
}

// AirframesWait works out, from the headers of a reply, how long to keep between
// requests, and how long to send none because a limit is used up. RateLimit-Policy
// gives each window's quota q and length w; RateLimit what is left, a, and the
// seconds w until it starts again. ok is false when the reply says nothing.
func AirframesWait(h http.Header) (interval, stop time.Duration, ok bool) {
	policy := rateWindows(h.Get("RateLimit-Policy"))
	shortest := 0
	for _, p := range policy {
		if p["q"] > 0 && (shortest == 0 || p["w"] < shortest) {
			shortest = p["w"]
		}
	}
	for name, left := range rateWindows(h.Get("RateLimit")) {
		available, hasAvailable := left["a"]
		reset := time.Duration(min(left["w"], 86400)) * time.Second
		if !hasAvailable || reset <= 0 {
			continue
		}
		ok = true
		quota := policy[name]["q"]
		switch {
		case available == 0:
			stop = max(stop, reset)
		// Running low: what is left is spread over the rest of the window.
		case available <= quota/10 || quota == 0:
			interval = max(interval, reset/time.Duration(available))
		// Otherwise the rate of the shortest window keeps within it.
		case policy[name]["w"] == shortest:
			interval = max(interval, time.Duration(shortest)*time.Second/time.Duration(quota))
		}
	}
	return interval, stop, ok
}

// Get asks Airframes for path and reads the reply into out, which is left as it
// is when there is nothing.
func (a AirframesAnnotator) Get(s *core.Store, lifetime time.Duration, query string, out any, path ...string) error {
	base := a.URL
	if base == "" {
		base = airframesURL
	}
	address, err := serviceURL(base, path...)
	if err != nil {
		return err
	}
	req, err := core.NewRequest("GET", address, nil)
	if err != nil {
		return err
	}
	// What the configured URL holds stays.
	if query != "" {
		req.URL.RawQuery = strings.TrimPrefix(req.URL.RawQuery+"&"+query, "&")
	}
	req.Header.Set("X-API-Key", a.APIKey)
	pace := core.LimiterFor(s, base)
	said := core.Keep(s, AirframesKey{base}, func() *AirframesPace { return &AirframesPace{Interval: AirframesInterval} })
	_, err = core.Lookup{
		Req: req, Lifetime: lifetime, MissingLifetime: unknownLifetime, NothingLifetime: unknownLifetime,
		Gate: func() error {
			said.lock.Lock()
			interval := said.Interval
			said.lock.Unlock()
			return pace.Wait(interval, 0)
		},
		Header: func(h http.Header) {
			interval, stop, ok := AirframesWait(h)
			if !ok {
				return
			}
			// None when only a longer window is named: the pace stays.
			if interval > 0 {
				said.lock.Lock()
				said.Interval = interval
				said.lock.Unlock()
			}
			if stop > 0 {
				pace.Block(stop)
			}
		},
	}.Get(s, func(body []byte) error {
		// Not found is an empty reply.
		if len(body) == 0 {
			return core.ErrNothing
		}
		return json.Unmarshal(body, out)
	})
	if err != nil {
		pace.Failed(err)
	}
	return err
}

type airframesAirline struct {
	Name string `json:"name"`
}

type airframesAircraft struct {
	ICAO         string           `json:"icao"`
	Tail         string           `json:"tail"`
	TypeCode     string           `json:"icaoType"`
	Manufacturer string           `json:"manufacturer"`
	Model        string           `json:"manufacturerModel"`
	Airline      airframesAirline `json:"airline"`
}

type airframesFlight struct {
	Flight      string           `json:"flight"`
	ICAO        string           `json:"flightIcao"`
	IATA        string           `json:"flightIata"`
	Origin      string           `json:"departingAirport"`
	Destination string           `json:"destinationAirport"`
	Airline     airframesAirline `json:"airline"`
}

// flightNumber writes a flight number without the zeros it may be padded with,
// so that DL0042 and DL42 are the same.
func flightNumber(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if parts := flightNumberForm.FindStringSubmatch(s); parts != nil {
		return parts[1] + strings.TrimLeft(parts[2], "0")
	}
	return s
}

// route finds, among the aircraft's recent messages, the newest route of the
// flight the message names.
func (a AirframesAnnotator) route(s *core.Store, icao string, m core.APMessage) (airframesFlight, error) {
	var ours []string
	if flight := core.GetAPMessageCommonFieldAsString(m, "FlightNumber"); flight != "" {
		forms := FlightForms(s, flight, core.GetAPMessageCommonFieldAsString(m, "TailCode"), nil)
		for _, form := range []string{flight, forms.FlightNumberICAO, forms.FlightNumberIATA} {
			if form != "" {
				ours = append(ours, flightNumber(form))
			}
		}
	}
	// Without a flight number the newest route may be the previous leg's.
	if len(ours) == 0 {
		return airframesFlight{}, nil
	}
	var recent []struct {
		Flight *airframesFlight `json:"flight"`
	}
	query := "icao=" + icao + "&timeframe=last-6-hours&limit=10"
	err := a.Get(s, airframesRouteLifetime, query, &recent, "v1", "messages")
	// Every flight of this aircraft is hidden, whichever has the route, also of
	// a reply that is only partly read.
	for _, message := range recent {
		if f := message.Flight; f != nil {
			core.NoteIdentities(m, core.Identity{Flight: f.Flight}, core.Identity{Flight: f.ICAO}, core.Identity{Flight: f.IATA}, core.Identity{Owner: f.Airline.Name})
		}
	}
	if err != nil {
		return airframesFlight{}, err
	}
	for _, message := range recent {
		f := message.Flight
		if f == nil || f.Origin == "" && f.Destination == "" {
			continue
		}
		matches := false
		for _, theirs := range []string{f.Flight, f.ICAO, f.IATA} {
			for _, form := range ours {
				matches = matches || theirs != "" && flightNumber(theirs) == form
			}
		}
		if matches {
			return *f, nil
		}
	}
	return airframesFlight{}, nil
}

// instruction finds, among the aircraft's recent CPDLC messages, the ground's
// message that this one replies to.
// shortcut: an instruction split over several ACARS blocks is not matched; join
// the blocks if long clearances are wanted.
func (a AirframesAnnotator) instruction(s *core.Store, icao string, m core.APMessage) (string, error) {
	if core.GetAPMessageCommonFieldAsString(m, "Kind") != core.KindCPDLC || core.GetAPMessageCommonFieldAsString(m, "From") != core.FromAircraft {
		return "", nil
	}
	reply, ok := core.ReadCPDLCMessage(core.GetAPMessageCommonFieldAsString(m, "Label"), core.FromAircraft,
		core.GetAPMessageCommonFieldAsString(m, "MessageText"), core.GetAPMessageCommonFieldAsString(m, "ARINC622"))
	if !ok || reply.Reference == nil {
		return "", nil
	}
	var sent []struct {
		Label     string    `json:"label"`
		Text      string    `json:"text"`
		Direction string    `json:"linkDirection"`
		Timestamp time.Time `json:"timestamp"`
	}
	// Never from the cache: the instruction may be seconds old.
	query := "icao=" + icao + "&timeframe=last-hour&limit=100&text=" + core.CPDLCApplication
	if err := a.Get(s, 0, query, &sent, "v1", "messages"); err != nil {
		return "", err
	}
	at := time.Unix(core.GetAPMessageCommonFieldAsInt64(m, "UnixTimestamp"), 0)
	var latest time.Time
	var instruction string
	for _, message := range sent {
		age := at.Sub(message.Timestamp)
		if message.Direction != core.SentDirection[core.FromGroundStation] || age > airframesInstructionAge ||
			age < -airframesInstructionSlack || message.Timestamp.Before(latest) {
			continue
		}
		asked, ok := core.ReadCPDLCMessage(message.Label, core.FromGroundStation, message.Text, "")
		if !ok || !asked.Intact || asked.Number == nil || *asked.Number != *reply.Reference ||
			asked.Facility != "" && reply.Facility != "" && asked.Facility != reply.Facility {
			continue
		}
		latest, instruction = message.Timestamp, strings.Join(asked.Elements, "\n")
	}
	return core.Trunc(core.TranslatedTextLimit, core.NormalizeText(instruction)), nil
}

func (a AirframesAnnotator) lookUp(s *core.Store, m core.APMessage) (found airframesFields, err error) {
	icao := core.ICAOAddress(core.GetAPMessageCommonFieldAsString(m, "ICAO"))
	var aircraft airframesAircraft
	switch tail := core.OutboundID(core.GetAPMessageCommonFieldAsString(m, "TailCode")); {
	case icao != "":
		err = a.Get(s, airframesAircraftLifetime, "", &aircraft, "v1", "airframes", "icao", icao)
	case tail != "":
		err = a.Get(s, airframesAircraftLifetime, "", &aircraft, "v1", "airframes", "tail", tail)
		icao = core.ICAOAddress(aircraft.ICAO)
	}
	core.NoteIdentities(m, core.Identity{Tail: aircraft.Tail, ICAO: aircraft.ICAO, Owner: aircraft.Airline.Name})
	found = airframesFields{
		TypeCode: aircraft.TypeCode, Manufacturer: aircraft.Manufacturer,
		Model: aircraft.Model, Airline: aircraft.Airline.Name,
	}
	if err != nil || icao == "" {
		return found, err
	}
	flight, routeErr := a.route(s, icao, m)
	found.Flight, found.Origin, found.Destination = flight.Flight, flight.Origin, flight.Destination
	found.FlightAirline = flight.Airline.Name
	// Neither lookup waits for the other to work.
	found.Instruction, err = a.instruction(s, icao, m)
	return found, errors.Join(core.QuietRateLimit(a.Name(), routeErr), core.QuietRateLimit(a.Name(), err))
}

func (a AirframesAnnotator) Annotate(s *core.Store, m core.APMessage) (core.APMessage, error) {
	found, err := a.lookUp(s, m)
	err = core.QuietRateLimit(a.Name(), err)
	if found == (airframesFields{}) {
		return m, err
	}
	added := AddFields(core.APMessage{}, found, a.Name(), a.SelectedFields)
	if len(added) > 0 {
		added[a.Name()+".Credit"] = AirframesCredit
	}
	return core.MergeAPMessages(m, added), err
}

// The fields of a looked-up route, and the CPDLC instruction, which may hold a
// route clearance. No public receiver is ever sent them.
var AirframesRouteFields = []string{"Flight", "FlightAirline", "Origin", "Destination", "Instruction"}

// WithoutRoute is a copy of the message without those or adsbdb's route.
func WithoutRoute(m core.APMessage) core.APMessage {
	without := maps.Clone(m)
	for _, field := range AirframesRouteFields {
		delete(without, AirframesAnnotator{}.Name()+"."+field)
	}
	weather := weatherFromRoute(m)
	maps.DeleteFunc(without, func(field string, _ any) bool {
		return strings.HasPrefix(field, "ADSBdbAnnotator.Route.") ||
			weather && strings.HasPrefix(field, WeatherAnnotator{}.Name()+".")
	})
	return without
}
