package annotators

import (
	"encoding/json"
	"errors"
	"reflect"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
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
	// Look up the aircraft, and the route of its flight, at adsbdb.com. The registration or ICAO address and the callsign are sent to it. Routes may not be copied or published: receivers marked Public are not sent the ADSBdbAnnotator.Route fields, and what else gets them is up to you, see docs/THIRD_PARTY_DATA.md.
	Enabled bool `json:",omitempty" jsonschema:"required" default:"true"`
	// Base URL, if not adsbdb's own.
	URL string `json:",omitempty" secret:"true" sendsto:"true"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a ADSBdbAnnotator) Info() core.ModuleInfo {
	return core.ModuleInfo{
		Block:     "ADSBdb",
		Required:  []string{"Enabled"},
		Addresses: []core.TextSetting{{Name: "URL", Value: a.URL}},
		Fields:    []core.FieldSetting{{Name: "SelectedFields", Fields: a.SelectedFields}},
	}
}

func (a *ADSBdbAnnotator) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "URL", Value: &a.URL}}
}

func (a ADSBdbAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a ADSBdbAnnotator) Configured() bool {
	return a.Enabled
}

func (a ADSBdbAnnotator) GetDefaultFields() []string {
	return core.FieldNames(a.Name(), a.Samples()...)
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

func (a ADSBdbAnnotator) Samples() []any {
	return []any{adsbdbFields{}}
}

// Ask reads one answer into out. It leaves out as it is when adsbdb does not
// know.
func (a ADSBdbAnnotator) Ask(s *core.Store, lifetime time.Duration, kind, id string, out any) error {
	base := a.URL
	if base == "" {
		base = adsbdbURL
	}
	address, err := serviceURL(base, "v0", kind, id)
	if err != nil {
		return err
	}
	req, err := core.NewRequest("GET", address, nil)
	if err != nil {
		return err
	}
	pace := core.LimiterFor(s, base)
	_, err = core.Lookup{
		Req: req, Lifetime: lifetime, MissingLifetime: unknownLifetime,
		Gate: func() error { return pace.Wait(adsbdbInterval, 0) },
	}.Get(s, func(body []byte) error {
		// Empty is what a 404 leaves: adsbdb does not know.
		if len(body) == 0 {
			return nil
		}
		return json.Unmarshal(body, &struct {
			Response any `json:"response"`
		}{out})
	})
	if err != nil {
		pace.Failed(err)
	}
	return err
}

// lookUp finds what adsbdb knows. Either part may be empty.
func (a ADSBdbAnnotator) lookUp(s *core.Store, m core.APMessage) (found adsbdbFields, errs error) {
	note := func(err error) {
		if errors.Is(err, core.ErrRateLimited) {
			log.Debug(core.Aside("%s: %s, skipping", a.Name(), err))
		} else {
			errs = errors.Join(errs, err)
		}
	}
	var aircraft struct{ Aircraft adsbdbAircraft }
	for _, id := range []string{
		core.ICAOAddress(core.GetAPMessageCommonFieldAsString(m, "ICAO")),
		core.OutboundID(core.GetAPMessageCommonFieldAsString(m, "TailCode")),
	} {
		if id == "" || aircraft.Aircraft != (adsbdbAircraft{}) {
			continue
		}
		if err := a.Ask(s, aircraftLifetime, "aircraft", id, &aircraft); err != nil {
			note(err)
			break
		}
	}
	found.Aircraft = aircraft.Aircraft
	found.Aircraft.PhotoLink, found.Aircraft.ThumbnailLink = core.WebLink(found.Aircraft.PhotoLink), core.WebLink(found.Aircraft.ThumbnailLink)

	// adsbdb knows far more routes by the ICAO form. The Airline annotator, if
	// it ran and passed it on, has made it with the user's codes.
	callsign := core.GetAPMessageCommonFieldAsString(m, "FlightNumberICAO")
	if callsign == "" {
		var airlines []AirlineAnnotator
		for _, step := range AnnotateSteps() {
			airlines = append(airlines, step.Airline)
		}
		callsign = FlightForms(s, core.GetAPMessageCommonFieldAsString(m, "FlightNumber"),
			core.GetAPMessageCommonFieldAsString(m, "TailCode"), userAirlineCodes(airlines...)).FlightNumberICAO
	}
	if callsign != "" {
		var route struct {
			Route adsbdbRoute `json:"flightroute"`
		}
		if err := a.Ask(s, routeLifetime, "callsign", callsign, &route); err != nil {
			note(err)
		}
		found.Route = route.Route
	}
	return found, errs
}

func (a ADSBdbAnnotator) Annotate(s *core.Store, m core.APMessage) (core.APMessage, error) {
	found, err := a.lookUp(s, m)
	if found == (adsbdbFields{}) {
		return m, err
	}
	found.Credit = adsbdbCredit
	added := core.FormatAsAPMessage(found, a.Name())
	// An empty value or 0 here is one adsbdb did not send.
	for key, value := range added {
		if value == "" || value == float64(0) {
			delete(added, key)
		}
	}
	core.SelectAnnotated(m, added, a.SelectedFields)
	return core.MergeAPMessages(m, added), err
}
