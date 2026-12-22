package main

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
)

const (
	airframesURL = "https://api.airframes.io"
	// The pace until the service has said what it allows.
	airframesInterval = time.Second
	// Aircraft change little; routes change at every turnaround.
	airframesAircraftLifetime = 24 * time.Hour
	airframesRouteLifetime    = 10 * time.Minute
	// How long before a CPDLC reply its instruction may have been sent, and how
	// far the receiver's clock and Airframes' may differ.
	airframesInstructionAge   = 5 * time.Minute
	airframesInstructionSlack = 5 * time.Second
	// The line Airframes asks to be credited with.
	airframesCredit = "Data provided by Airframes.io and its community of feeders. https://airframes.io" //nolint:gosec // a credit line, not a credential
)

type AirframesAnnotator struct {
	// Add the aircraft's type and airline, the route of the message's flight number and, to a CPDLC reply from the aircraft, the ground instruction it answers, as Airframes knows them. The ICAO address or tail code is sent to it, with your key. Nothing it says is sent to a receiver marked Public, unless AllowPublicRepost is set, and the flight, its airline, its route and the instruction never are. See THIRD_PARTY_DATA.md.
	Enabled bool `json:",omitempty" jsonschema:"required" default:"true"`
	// API key of your Airframes account.
	APIKey string `json:",omitempty" jsonschema:"required" default:"af_your_key"`
	// Also send the type and the aircraft's airline Airframes gave to receivers marked Public, never the flight, its airline, its route or a CPDLC instruction. Its terms require arrangement for some kinds of redistribution: ask them first.
	AllowPublicRepost bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Base URL, if not Airframes' own.
	URL string `json:",omitempty"`
	// Only provide these fields to future steps. The credit line is kept with any of them.
	SelectedFields []string
}

func (a AirframesAnnotator) info() moduleInfo {
	info := moduleInfo{
		block:     "Airframes",
		required:  []string{"Enabled", "APIKey"},
		addresses: []textSetting{{"URL", a.URL}},
		fields:    []fieldSetting{{"SelectedFields", a.SelectedFields}},
	}
	if a.APIKey != "" && a.URL != "" && !strings.HasPrefix(a.URL, "file:") && secureDownloadURL(a.URL) != nil {
		info.problems = append(info.problems, fmt.Errorf("%s: URL must be https://, as your key is sent to it", info.block))
	}
	return info
}

func (a *AirframesAnnotator) secrets() []secretSetting {
	return []secretSetting{{"APIKey", &a.APIKey}, {"URL", &a.URL}}
}

func (a AirframesAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a AirframesAnnotator) Configured() bool {
	return a.Enabled && a.APIKey != ""
}

func (a AirframesAnnotator) GetDefaultFields() []string {
	return fieldNames(a.Name(), a.samples()...)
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

func (a AirframesAnnotator) samples() []any {
	return []any{airframesFields{}}
}

// airframesPace is what the service last said about its limits.
type airframesPace struct {
	lock     sync.Mutex
	interval time.Duration
}

type airframesKey struct{ base string }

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

// airframesWait works out, from the headers of a reply, how long to keep between
// requests, and how long to send none because a limit is used up. RateLimit-Policy
// gives each window's quota q and length w; RateLimit what is left, a, and the
// seconds w until it starts again. ok is false when the reply says nothing.
func airframesWait(h http.Header) (interval, stop time.Duration, ok bool) {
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

// get asks Airframes for path and reads the reply into out, which is left as it
// is when there is nothing.
func (a AirframesAnnotator) get(s *store, lifetime time.Duration, query string, out any, path ...string) error {
	base := a.URL
	if base == "" {
		base = airframesURL
	}
	address, err := serviceURL(base, path...)
	if err != nil {
		return err
	}
	req, err := newRequest("GET", address, nil)
	if err != nil {
		return err
	}
	// What the configured URL holds stays.
	if query != "" {
		req.URL.RawQuery = strings.TrimPrefix(req.URL.RawQuery+"&"+query, "&")
	}
	req.Header.Set("X-API-Key", a.APIKey)
	pace := limiterFor(s, base)
	said := keep(s, airframesKey{base}, func() *airframesPace { return &airframesPace{interval: airframesInterval} })
	_, err = lookup{
		req: req, lifetime: lifetime, missingLifetime: unknownLifetime, nothingLifetime: unknownLifetime,
		gate: func() error {
			said.lock.Lock()
			interval := said.interval
			said.lock.Unlock()
			return pace.wait(interval, 0)
		},
		header: func(h http.Header) {
			interval, stop, ok := airframesWait(h)
			if !ok {
				return
			}
			// None when only a longer window is named: the pace stays.
			if interval > 0 {
				said.lock.Lock()
				said.interval = interval
				said.lock.Unlock()
			}
			if stop > 0 {
				pace.block(stop)
			}
		},
	}.get(s, func(body []byte) error {
		// Not found is an empty reply.
		if len(body) == 0 {
			return errNothing
		}
		return json.Unmarshal(body, out)
	})
	if err != nil {
		pace.failed(err)
	}
	return err
}

type airframesAirline struct {
	Name string `json:"name"`
}

type airframesAircraft struct {
	ICAO         string           `json:"icao"`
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
func (a AirframesAnnotator) route(s *store, icao string, m APMessage) (airframesFlight, error) {
	var ours []string
	if flight := GetAPMessageCommonFieldAsString(m, "FlightNumber"); flight != "" {
		forms := flightForms(s, flight, GetAPMessageCommonFieldAsString(m, "TailCode"), nil)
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
	if err := a.get(s, airframesRouteLifetime, query, &recent, "v1", "messages"); err != nil {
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
func (a AirframesAnnotator) instruction(s *store, icao string, m APMessage) (string, error) {
	if GetAPMessageCommonFieldAsString(m, "Kind") != kindCPDLC || GetAPMessageCommonFieldAsString(m, "From") != fromAircraft {
		return "", nil
	}
	reply, ok := readCPDLCMessage(GetAPMessageCommonFieldAsString(m, "Label"), fromAircraft,
		GetAPMessageCommonFieldAsString(m, "MessageText"), GetAPMessageCommonFieldAsString(m, "ARINC622"))
	if !ok || reply.reference == nil {
		return "", nil
	}
	var sent []struct {
		Label     string    `json:"label"`
		Text      string    `json:"text"`
		Direction string    `json:"linkDirection"`
		Timestamp time.Time `json:"timestamp"`
	}
	// Never from the cache: the instruction may be seconds old.
	query := "icao=" + icao + "&timeframe=last-hour&limit=100&text=" + cpdlcApplication
	if err := a.get(s, 0, query, &sent, "v1", "messages"); err != nil {
		return "", err
	}
	at := time.Unix(GetAPMessageCommonFieldAsInt64(m, "UnixTimestamp"), 0)
	var latest time.Time
	var instruction string
	for _, message := range sent {
		age := at.Sub(message.Timestamp)
		if message.Direction != sentDirection[fromTower] || age > airframesInstructionAge ||
			age < -airframesInstructionSlack || message.Timestamp.Before(latest) {
			continue
		}
		asked, ok := readCPDLCMessage(message.Label, fromTower, message.Text, "")
		if !ok || !asked.intact || asked.number == nil || *asked.number != *reply.reference ||
			asked.facility != "" && reply.facility != "" && asked.facility != reply.facility {
			continue
		}
		latest, instruction = message.Timestamp, strings.Join(asked.elements, "\n")
	}
	return trunc(translatedTextLimit, normalizeText(instruction)), nil
}

func (a AirframesAnnotator) lookUp(s *store, m APMessage) (found airframesFields, err error) {
	icao := icaoAddress(GetAPMessageCommonFieldAsString(m, "ICAO"))
	var aircraft airframesAircraft
	switch tail := outboundID(GetAPMessageCommonFieldAsString(m, "TailCode")); {
	case icao != "":
		err = a.get(s, airframesAircraftLifetime, "", &aircraft, "v1", "airframes", "icao", icao)
	case tail != "":
		err = a.get(s, airframesAircraftLifetime, "", &aircraft, "v1", "airframes", "tail", tail)
		icao = icaoAddress(aircraft.ICAO)
	}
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
	return found, errors.Join(quietRateLimit(a.Name(), routeErr), quietRateLimit(a.Name(), err))
}

func (a AirframesAnnotator) Annotate(s *store, m APMessage) (APMessage, error) {
	found, err := a.lookUp(s, m)
	err = quietRateLimit(a.Name(), err)
	if found == (airframesFields{}) {
		return m, err
	}
	added := addFields(APMessage{}, found, a.Name(), a.SelectedFields)
	if len(added) > 0 {
		added[a.Name()+".Credit"] = airframesCredit
	}
	return MergeAPMessages(m, added), err
}

// The fields of a looked-up route, and the CPDLC instruction, which may hold a
// route clearance. No public receiver is ever sent them.
var airframesRouteFields = []string{"Flight", "FlightAirline", "Origin", "Destination", "Instruction"}

// withoutRoute is a copy of the message without those or adsbdb's route.
func withoutRoute(m APMessage) APMessage {
	without := maps.Clone(m)
	for _, field := range airframesRouteFields {
		delete(without, AirframesAnnotator{}.Name()+"."+field)
	}
	weather := weatherFromRoute(m)
	maps.DeleteFunc(without, func(field string, _ any) bool {
		return strings.HasPrefix(field, "ADSBdbAnnotator.Route.") ||
			weather && strings.HasPrefix(field, WeatherAnnotator{}.Name()+".")
	})
	return without
}
