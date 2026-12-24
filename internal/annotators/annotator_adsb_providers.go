package annotators

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

const ProviderTar1090 = "tar1090"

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
	case ProviderTar1090:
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
	Name string `jsonschema:"required,enum=tar1090,enum=adsb.lol,enum=airplanes.live,enum=adsb.fi" default:"adsb.lol" sendsto:"true"`
	// Base URL. Required for tar1090; the others have their public address.
	URL string `json:",omitempty" secret:"true" sendsto:"true"`
	// For tar1090: its address that people reading your messages can open. Set it to add Tar1090Link; URL is never linked.
	PublicURL string `json:",omitempty"`
	// Key to send, if you have one. An adsb.lol feeder key raises its daily limit from 500 to 7,200.
	APIKey string `json:",omitempty" secret:"true"`
	// Header the key is sent in. Unset means x-api-key.
	APIKeyHeader string `json:",omitempty"`
}

type ADSBProvidersAnnotator struct {
	// Where to look up an aircraft, in order, until one has its position. tar1090 is your own receiver; adsb.lol, airplanes.live and adsb.fi are free services with their own terms (see docs/THIRD_PARTY_DATA.md). airplanes.live may only answer people who feed it.
	Providers []ADSBProvider `jsonschema:"required"`
	// Geolocation to use for distance calculations (LAT,LON).
	ReferenceGeolocation string `default:"35.6244416,139.7753782"`
	// Add Military, Interesting, PIA and LADD, from the service's aircraft database.
	DatabaseFlags bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a ADSBProvidersAnnotator) Info() core.ModuleInfo {
	info := core.ModuleInfo{
		Block:    "ADSBProviders",
		Required: []string{"Providers"},
		Fields:   []core.FieldSetting{{Name: "SelectedFields", Fields: a.SelectedFields}},
	}
	for i, p := range a.Providers {
		setting := fmt.Sprintf("Providers[%d]", i)
		info.Addresses = append(info.Addresses, core.TextSetting{Name: setting + ".URL", Value: p.URL}, core.TextSetting{Name: setting + ".PublicURL", Value: p.PublicURL})
		if _, ok := adsbServiceNamed(p.Name); !ok {
			info.Problems = append(info.Problems, fmt.Errorf("%s: %s.Name %q is not one of tar1090, adsb.lol, airplanes.live, adsb.fi", info.Block, setting, p.Name))
		}
		if p.Name == ProviderTar1090 && p.URL == "" {
			info.Problems = append(info.Problems, fmt.Errorf("%s: %s.URL is needed for tar1090", info.Block, setting))
		}
	}
	if err := checkReference(info.Block, a.ReferenceGeolocation); err != nil {
		info.Problems = append(info.Problems, err)
	}
	return info
}

func (a *ADSBProvidersAnnotator) Secrets() (secrets []core.SecretSetting) {
	for i := range a.Providers {
		p := &a.Providers[i]
		secrets = append(secrets,
			core.SecretSetting{Name: fmt.Sprintf("Providers[%d].URL", i), Value: &p.URL},
			core.SecretSetting{Name: fmt.Sprintf("Providers[%d].APIKey", i), Value: &p.APIKey})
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
	return core.FieldNames(a.Name(), a.Samples()...)
}

// providerCredit says where the data came from.
type providerCredit struct {
	Source, Credit string
}

func (a ADSBProvidersAnnotator) Samples() []any {
	return []any{TJSONAircraft{NavModes: make([]string, 1)}, AircraftPosition{}, core.MapLinks{}, providerCredit{}, databaseFlags{}}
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

// Find asks one provider about the aircraft.
func (a ADSBProvidersAnnotator) Find(s *core.Store, m core.APMessage, p ADSBProvider, icao, tail string) (found foundAircraft, err error) {
	found.provider = p
	if p.Name == ProviderTar1090 {
		found.aircraft, found.source, err = Tar1090Annotator{URL: p.URL}.SingleAircraftQuery(s, m, icao, tail)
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
		kind, id = service.registration, core.OutboundID(tail)
	}
	entries, err := a.Ask(s, p, service, base, kind, id)
	if err != nil {
		return found, err
	}
	found.aircraft, found.source, err = matchAircraft(m, entries, icao, tail)
	return found, err
}

// serviceURL adds a path to a service's base URL, which may hold a query.
func serviceURL(base string, path ...string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", core.RedactError(err)
	}
	for i := range path {
		path[i] = url.PathEscape(path[i])
	}
	return u.JoinPath(path...).String(), nil //nolint:gosec // each part is escaped above, and the host is from the config
}

// Ask makes one lookup of the v2 API that ADS-B Exchange started and the free
// services copy.
func (a ADSBProvidersAnnotator) Ask(s *core.Store, p ADSBProvider, service adsbService, base, kind, id string) ([]tarEntry, error) {
	address, err := serviceURL(base, "v2", kind, id)
	if err != nil {
		return nil, err
	}
	req, err := core.NewRequest("GET", address, nil)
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
	pace := core.LimiterFor(s, base)
	// readsb calls the list "ac" here and "aircraft" elsewhere.
	var reply struct {
		AC       []json.RawMessage `json:"ac"`
		Aircraft []json.RawMessage `json:"aircraft"`
	}
	_, err = core.Lookup{
		Req: req, Lifetime: core.PositionLifetime, NothingLifetime: core.UnseenLifetime,
		Gate: func() error { return pace.Wait(adsbInterval, perDay) },
	}.Get(s, func(body []byte) error {
		if err := json.Unmarshal(body, &reply); err != nil {
			return err
		}
		// A list that is there and empty, not one that is missing.
		if (reply.AC != nil || reply.Aircraft != nil) && len(reply.AC)+len(reply.Aircraft) == 0 {
			return core.ErrNothing
		}
		return nil
	})
	if err != nil {
		pace.Failed(err)
		return nil, err
	}
	return readEntries(a.Name(), slices.Concat(reply.AC, reply.Aircraft)), nil
}

func (a ADSBProvidersAnnotator) Annotate(s *core.Store, m core.APMessage) (core.APMessage, error) {
	tail := core.GetAPMessageCommonFieldAsString(m, "TailCode")
	icao := core.ICAOAddress(core.GetAPMessageCommonFieldAsString(m, "ICAO"))
	if icao == "" && core.OutboundID(tail) == "" {
		log.Debug(core.Aside("%s: did not find a tail code or ICAO address in message, this is not unusual", a.Name()))
		return m, nil
	}
	var best foundAircraft
	var errs error
	for _, p := range a.Providers {
		found, err := a.Find(s, m, p, icao, tail)
		// Also of an answer that another one replaces.
		core.NoteIdentities(m, core.Identity{Tail: found.aircraft.Registration, Flight: found.aircraft.Callsign, ICAO: found.aircraft.Hex, Owner: found.aircraft.AircraftOwnerOperator})
		switch {
		case errors.Is(err, core.ErrRateLimited):
			log.Debug(core.Aside("%s: %s: %s, skipping it", a.Name(), p.Name, err))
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

	added := core.FormatAsAPMessage(best.aircraft, a.Name())
	dropAbsent(added, reflect.TypeFor[TJSONAircraft](), a.Name(), best.source)
	position, err := positionFields(a.Name(), a.ReferenceGeolocation, best.aircraft.Latitude, best.aircraft.Longitude)
	core.MergeAPMessages(added, position)
	// Only your own tar1090 is known to show what it found.
	public := ""
	if best.provider.Name == ProviderTar1090 {
		public = best.provider.PublicURL
	}
	core.MergeAPMessages(added, core.MakeMapLinks(a.Name(), public, best.aircraft.Hex, best.aircraft.Latitude, best.aircraft.Longitude))
	added[a.Name()+".Source"] = best.provider.Name
	if service, _ := adsbServiceNamed(best.provider.Name); service.credit != "" {
		added[a.Name()+".Credit"] = service.credit
	}
	core.AddOldNames(added)
	if a.DatabaseFlags {
		core.MergeAPMessages(added, databaseFlagFields(a.Name(), best.source))
	}
	core.SelectAnnotated(m, added, a.SelectedFields)
	return core.MergeAPMessages(m, added), errors.Join(errs, err)
}
