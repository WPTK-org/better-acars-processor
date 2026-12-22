package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"time"

	log "github.com/sirupsen/logrus"
)

const providerTar1090 = "tar1090"

// adsbService is what is known about one of the free ADS-B services.
type adsbService struct {
	url string
	// The path segment of a lookup by registration.
	registration string
	// Requests in 24 hours, without and with a key; 0 is no daily limit.
	perDay, perDayWithKey int
	credit                string
}

// adsbServiceNamed returns the service a provider names. All take one request a
// second.
func adsbServiceNamed(name string) (adsbService, bool) {
	switch name {
	case providerTar1090:
		return adsbService{}, true
	case "adsb.lol":
		return adsbService{"https://api.adsb.lol", "reg", 500, 7200, "Data: adsb.lol (ODbL) https://adsb.lol"}, true
	case "airplanes.live":
		return adsbService{"https://api.airplanes.live", "reg", 0, 0, "Data: airplanes.live https://airplanes.live"}, true
	case "adsb.fi":
		return adsbService{"https://opendata.adsb.fi/api", "registration", 0, 0, "Data: adsb.fi https://adsb.fi"}, true
	}
	return adsbService{}, false
}

const adsbInterval = time.Second

// ADSBProvider is one place to look an aircraft up.
type ADSBProvider struct {
	// Which service this is: tar1090 (your own), adsb.lol, airplanes.live or adsb.fi.
	Name string `jsonschema:"required,enum=tar1090,enum=adsb.lol,enum=airplanes.live,enum=adsb.fi" default:"adsb.lol"`
	// Base URL. Required for tar1090; the others have their public address.
	URL string `json:",omitempty"`
	// For tar1090: its address that people reading your messages can open. Set it to add Tar1090Link; URL is never linked.
	PublicURL string `json:",omitempty"`
	// Key to send, if you have one. An adsb.lol feeder key raises its daily limit from 500 to 7,200.
	APIKey string `json:",omitempty"`
	// Header the key is sent in. Unset means x-api-key.
	APIKeyHeader string `json:",omitempty"`
}

type ADSBProvidersAnnotator struct {
	// Where to look up an aircraft, in order, until one has its position. tar1090 is your own receiver; adsb.lol, airplanes.live and adsb.fi are free services with their own terms (see THIRD_PARTY_DATA.md). airplanes.live may only answer people who feed it.
	Providers []ADSBProvider `jsonschema:"required"`
	// Geolocation to use for distance calculations (LAT,LON).
	ReferenceGeolocation string `default:"35.6244416,139.7753782"`
	// Add Military, Interesting, PIA and LADD, from the service's aircraft database.
	DatabaseFlags bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a ADSBProvidersAnnotator) info() moduleInfo {
	info := moduleInfo{
		block:    "ADSBProviders",
		required: []string{"Providers"},
		fields:   []fieldSetting{{"SelectedFields", a.SelectedFields}},
	}
	for i, p := range a.Providers {
		setting := fmt.Sprintf("Providers[%d]", i)
		info.addresses = append(info.addresses, textSetting{setting + ".URL", p.URL}, textSetting{setting + ".PublicURL", p.PublicURL})
		if _, ok := adsbServiceNamed(p.Name); !ok {
			info.problems = append(info.problems, fmt.Errorf("%s: %s.Name %q is not one of tar1090, adsb.lol, airplanes.live, adsb.fi", info.block, setting, p.Name))
		}
		if p.Name == providerTar1090 && p.URL == "" {
			info.problems = append(info.problems, fmt.Errorf("%s: %s.URL is needed for tar1090", info.block, setting))
		}
	}
	if err := checkReference(info.block, a.ReferenceGeolocation); err != nil {
		info.problems = append(info.problems, err)
	}
	return info
}

func (a *ADSBProvidersAnnotator) secrets() (secrets []secretSetting) {
	for i := range a.Providers {
		p := &a.Providers[i]
		secrets = append(secrets,
			secretSetting{fmt.Sprintf("Providers[%d].URL", i), &p.URL},
			secretSetting{fmt.Sprintf("Providers[%d].APIKey", i), &p.APIKey})
	}
	return secrets
}

func (a ADSBProvidersAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a ADSBProvidersAnnotator) Configured() bool {
	return len(a.Providers) > 0
}

func (a ADSBProvidersAnnotator) GetDefaultFields() []string {
	return fieldNames(a.Name(), a.samples()...)
}

// providerCredit says where the data came from.
type providerCredit struct {
	Source, Credit string
}

func (a ADSBProvidersAnnotator) samples() []any {
	return []any{TJSONAircraft{NavModes: make([]string, 1)}, AircraftPosition{}, MapLinks{}, providerCredit{}, databaseFlags{}}
}

// foundAircraft is an answer: source is nil if there is none.
type foundAircraft struct {
	provider ADSBProvider
	aircraft TJSONAircraft
	source   map[string]json.RawMessage
}

func (f foundAircraft) hasPosition() bool {
	return f.aircraft.Latitude != 0 || f.aircraft.Longitude != 0
}

// find asks one provider about the aircraft.
func (a ADSBProvidersAnnotator) find(s *store, p ADSBProvider, icao, tail string) (found foundAircraft, err error) {
	found.provider = p
	if p.Name == providerTar1090 {
		found.aircraft, found.source, err = Tar1090Annotator{URL: p.URL}.SingleAircraftQuery(s, icao, tail)
		return found, err
	}
	service, _ := adsbServiceNamed(p.Name)
	base := p.URL
	if base == "" {
		base = service.url
	}
	// The services know an aircraft by its address, so with one the registration
	// is not asked about too: it would cost a second request to learn nothing.
	kind, id := "hex", icao
	if id == "" {
		kind, id = service.registration, outboundID(tail)
	}
	entries, err := a.ask(s, p, service, base, kind, id)
	if err != nil {
		return found, err
	}
	found.aircraft, found.source, err = matchAircraft(entries, icao, tail)
	return found, err
}

// serviceURL adds a path to a service's base URL, which may hold a query.
func serviceURL(base string, path ...string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", redactError(err)
	}
	for i := range path {
		path[i] = url.PathEscape(path[i])
	}
	return u.JoinPath(path...).String(), nil //nolint:gosec // each part is escaped above, and the host is from the config
}

// ask makes one lookup of the v2 API that ADS-B Exchange started and the free
// services copy.
func (a ADSBProvidersAnnotator) ask(s *store, p ADSBProvider, service adsbService, base, kind, id string) ([]tarEntry, error) {
	address, err := serviceURL(base, "v2", kind, id)
	if err != nil {
		return nil, err
	}
	req, err := newRequest("GET", address, nil)
	if err != nil {
		return nil, err
	}
	perDay := service.perDay
	if p.APIKey != "" {
		header := p.APIKeyHeader
		if header == "" {
			header = "x-api-key"
		}
		req.Header.Set(header, p.APIKey)
		perDay = service.perDayWithKey
	}
	pace := limiterFor(s, base)
	// readsb calls the list "ac" here and "aircraft" elsewhere.
	var reply struct {
		AC       []json.RawMessage `json:"ac"`
		Aircraft []json.RawMessage `json:"aircraft"`
	}
	_, err = lookup{
		req: req, lifetime: positionLifetime, nothingLifetime: unseenLifetime,
		gate: func() error { return pace.wait(adsbInterval, perDay) },
	}.get(s, func(body []byte) error {
		if err := json.Unmarshal(body, &reply); err != nil {
			return err
		}
		// A list that is there and empty, not one that is missing.
		if (reply.AC != nil || reply.Aircraft != nil) && len(reply.AC)+len(reply.Aircraft) == 0 {
			return errNothing
		}
		return nil
	})
	if err != nil {
		pace.failed(err)
		return nil, err
	}
	return readEntries(a.Name(), slices.Concat(reply.AC, reply.Aircraft)), nil
}

func (a ADSBProvidersAnnotator) Annotate(s *store, m APMessage) (APMessage, error) {
	tail := GetAPMessageCommonFieldAsString(m, "TailCode")
	icao := icaoAddress(GetAPMessageCommonFieldAsString(m, "ICAO"))
	if icao == "" && outboundID(tail) == "" {
		log.Debug(Aside("%s: did not find a tail code or ICAO address in message, this is not unusual", a.Name()))
		return m, nil
	}
	var best foundAircraft
	var errs error
	for _, p := range a.Providers {
		found, err := a.find(s, p, icao, tail)
		switch {
		case errors.Is(err, errRateLimited):
			log.Debug(Aside("%s: %s: %s, skipping it", a.Name(), p.Name, err))
		case err != nil:
			errs = errors.Join(errs, fmt.Errorf("%s: %w", p.Name, err))
		case found.source != nil && (best.source == nil || found.hasPosition()):
			best = found
		}
		if best.hasPosition() {
			break
		}
	}
	if best.source == nil {
		return m, errs
	}

	added := FormatAsAPMessage(best.aircraft, a.Name())
	dropAbsent(added, reflect.TypeFor[TJSONAircraft](), a.Name(), best.source)
	position, err := positionFields(a.Name(), a.ReferenceGeolocation, best.aircraft.Latitude, best.aircraft.Longitude)
	MergeAPMessages(added, position)
	// Only your own tar1090 is known to show what it found.
	public := ""
	if best.provider.Name == providerTar1090 {
		public = best.provider.PublicURL
	}
	MergeAPMessages(added, mapLinks(a.Name(), public, best.aircraft.Hex, best.aircraft.Latitude, best.aircraft.Longitude))
	added[a.Name()+".Source"] = best.provider.Name
	if service, _ := adsbServiceNamed(best.provider.Name); service.credit != "" {
		added[a.Name()+".Credit"] = service.credit
	}
	if a.DatabaseFlags {
		MergeAPMessages(added, databaseFlagFields(a.Name(), best.source))
	}
	selectAnnotated(m, added, a.SelectedFields)
	return MergeAPMessages(m, added), errors.Join(errs, err)
}
