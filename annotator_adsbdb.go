package main

import (
	"encoding/json"
	"errors"
	"reflect"
	"time"

	log "github.com/sirupsen/logrus"
)

const (
	adsbdbURL = "https://api.adsbdb.com"
	// adsbdb publishes no limit; this is well inside what a hobby service
	// should be asked.
	adsbdbInterval = 500 * time.Millisecond
	// How long an answer is kept, in memory only: adsbdb does not allow its
	// routes to be copied.
	aircraftLifetime = 24 * time.Hour
	routeLifetime    = 6 * time.Hour
	unknownLifetime  = time.Hour
	adsbdbCredit     = "Data: adsbdb https://www.adsbdb.com" //nolint:gosec // a credit line, not a credential
)

type ADSBdbAnnotator struct {
	// Look up the aircraft, and the route of its flight, at adsbdb.com. The registration or ICAO address and the callsign are sent to it. Routes may not be copied or published: receivers marked Public are not sent the ADSBdbAnnotator.Route fields, and what else gets them is up to you, see THIRD_PARTY_DATA.md.
	Enabled bool `json:",omitempty" jsonschema:"required" default:"true"`
	// Base URL, if not adsbdb's own.
	URL string `json:",omitempty"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a ADSBdbAnnotator) info() moduleInfo {
	return moduleInfo{
		block:     "ADSBdb",
		required:  []string{"Enabled"},
		addresses: []textSetting{{"URL", a.URL}},
		fields:    []fieldSetting{{"SelectedFields", a.SelectedFields}},
	}
}

func (a *ADSBdbAnnotator) secrets() []secretSetting {
	return []secretSetting{{"URL", &a.URL}}
}

func (a ADSBdbAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a ADSBdbAnnotator) Configured() bool {
	return a.Enabled
}

func (a ADSBdbAnnotator) GetDefaultFields() []string {
	return fieldNames(a.Name(), a.samples()...)
}

type adsbdbAircraft struct {
	Type             string `json:"type"`
	ICAOType         string `json:"icao_type"`
	Manufacturer     string `json:"manufacturer"`
	ModeS            string `json:"mode_s"`
	Registration     string `json:"registration"`
	RegisteredOwner  string `json:"registered_owner"`
	OwnerCountry     string `json:"registered_owner_country_name"`
	OperatorFlagCode string `json:"registered_owner_operator_flag_code"`
	PhotoLink        string `json:"url_photo"`
	ThumbnailLink    string `json:"url_photo_thumbnail"`
}

type adsbdbAirport struct {
	ICAOCode     string  `json:"icao_code"`
	IATACode     string  `json:"iata_code"`
	Name         string  `json:"name"`
	Municipality string  `json:"municipality"`
	Country      string  `json:"country_name"`
	Latitude     float64 `json:"latitude"`
	Longitude    float64 `json:"longitude"`
}

type adsbdbRoute struct {
	Callsign     string `json:"callsign"`
	CallsignICAO string `json:"callsign_icao"`
	CallsignIATA string `json:"callsign_iata"`
	Airline      struct {
		Name string `json:"name"`
		ICAO string `json:"icao"`
		IATA string `json:"iata"`
	} `json:"airline"`
	Origin      adsbdbAirport `json:"origin"`
	Destination adsbdbAirport `json:"destination"`
}

type adsbdbFields struct {
	Aircraft adsbdbAircraft
	Route    adsbdbRoute
	Credit   string
}

func (a ADSBdbAnnotator) samples() []any {
	return []any{adsbdbFields{}}
}

// ask reads one answer into out. It leaves out as it is when adsbdb does not
// know.
func (a ADSBdbAnnotator) ask(s *store, lifetime time.Duration, kind, id string, out any) error {
	base := a.URL
	if base == "" {
		base = adsbdbURL
	}
	address, err := serviceURL(base, "v0", kind, id)
	if err != nil {
		return err
	}
	req, err := newRequest("GET", address, nil)
	if err != nil {
		return err
	}
	pace := limiterFor(s, base)
	_, err = lookup{
		req: req, lifetime: lifetime, missingLifetime: unknownLifetime,
		gate: func() error { return pace.wait(adsbdbInterval, 0) },
	}.get(s, func(body []byte) error {
		// Empty is what a 404 leaves: adsbdb does not know.
		if len(body) == 0 {
			return nil
		}
		return json.Unmarshal(body, &struct {
			Response any `json:"response"`
		}{out})
	})
	if err != nil {
		pace.failed(err)
	}
	return err
}

// lookUp finds what adsbdb knows. Either part may be empty.
func (a ADSBdbAnnotator) lookUp(s *store, m APMessage) (found adsbdbFields, errs error) {
	note := func(err error) {
		if errors.Is(err, errRateLimited) {
			log.Debug(Aside("%s: %s, skipping", a.Name(), err))
		} else {
			errs = errors.Join(errs, err)
		}
	}
	var aircraft struct{ Aircraft adsbdbAircraft }
	for _, id := range []string{
		icaoAddress(GetAPMessageCommonFieldAsString(m, "ICAO")),
		outboundID(GetAPMessageCommonFieldAsString(m, "TailCode")),
	} {
		if id == "" || aircraft.Aircraft != (adsbdbAircraft{}) {
			continue
		}
		if err := a.ask(s, aircraftLifetime, "aircraft", id, &aircraft); err != nil {
			note(err)
			break
		}
	}
	found.Aircraft = aircraft.Aircraft
	found.Aircraft.PhotoLink, found.Aircraft.ThumbnailLink = webLink(found.Aircraft.PhotoLink), webLink(found.Aircraft.ThumbnailLink)

	// adsbdb knows far more routes by the ICAO form. The Airline annotator, if
	// it ran and passed it on, has made it with the user's codes.
	callsign := GetAPMessageCommonFieldAsString(m, "FlightNumberICAO")
	if callsign == "" {
		var airlines []AirlineAnnotator
		for _, step := range config.Steps {
			airlines = append(airlines, step.Annotate.Airline)
		}
		callsign = flightForms(s, GetAPMessageCommonFieldAsString(m, "FlightNumber"),
			GetAPMessageCommonFieldAsString(m, "TailCode"), userAirlineCodes(airlines...)).FlightNumberICAO
	}
	if callsign != "" {
		var route struct {
			Route adsbdbRoute `json:"flightroute"`
		}
		if err := a.ask(s, routeLifetime, "callsign", callsign, &route); err != nil {
			note(err)
		}
		found.Route = route.Route
	}
	return found, errs
}

func (a ADSBdbAnnotator) Annotate(s *store, m APMessage) (APMessage, error) {
	found, err := a.lookUp(s, m)
	if found == (adsbdbFields{}) {
		return m, err
	}
	found.Credit = adsbdbCredit
	added := FormatAsAPMessage(found, a.Name())
	// An empty value or 0 here is one adsbdb did not send.
	for key, value := range added {
		if value == "" || value == float64(0) {
			delete(added, key)
		}
	}
	selectAnnotated(m, added, a.SelectedFields)
	return MergeAPMessages(m, added), err
}
