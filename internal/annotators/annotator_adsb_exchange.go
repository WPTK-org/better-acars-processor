package annotators

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

var Adsbapiv2 = "https://adsbexchange-com1.p.rapidapi.com/v2/%s" // replaced in tests
const adsbapikeyheader = "x-rapidapi-key"                        //nolint:gosec // a header name

type ADSBExchangeAnnotator struct {
	// APIKey provided by signing up at ADSB-Exchange.
	APIKey string `jsonschema:"required" default:"example_key" secret:"true"`
	// Geolocation to use for distance calculations (LAT,LON).
	ReferenceGeolocation string `default:"35.6244416,139.7753782"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a ADSBExchangeAnnotator) Info() core.ModuleInfo {
	info := core.ModuleInfo{
		Block:    "ADSB",
		Required: []string{"APIKey"},
		Fields:   []core.FieldSetting{{Name: "SelectedFields", Fields: a.SelectedFields}},
	}
	if err := checkReference(info.Block, a.ReferenceGeolocation); err != nil {
		info.Problems = []error{err}
	}
	return info
}

func (a *ADSBExchangeAnnotator) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "APIKey", Value: &a.APIKey}}
}

func (a ADSBExchangeAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a ADSBExchangeAnnotator) GetDefaultFields() []string {
	return core.FieldNames(a.Name(), a.Samples()...)
}

// Samples are empty values of what the annotator reads.
func (a ADSBExchangeAnnotator) Samples() []any {
	// One aircraft with one of everything, so that its fields are listed.
	var sample SingleAircraftPosition
	sample.Aircraft = slices.Grow(sample.Aircraft, 1)[:1]
	sample.Aircraft[0].MLAT, sample.Aircraft[0].TISB = make([]any, 1), make([]any, 1)
	sample.Aircraft[0].MLAT[0], sample.Aircraft[0].TISB[0] = "", ""
	return []any{sample, AircraftPosition{}, core.MapLinks{}}
}

// https://www.adsbexchange.com/api/aircraft/v2/docs along with some guesswork
type SingleAircraftPosition struct {
	Aircraft []struct {
		HexCode                                       string   `json:"hex"`
		Type                                          string   `json:"type"`
		FlightNumber                                  string   `json:"flight"`
		AircraftTailCode                              string   `json:"r"`
		AircraftModel                                 string   `json:"t"`
		AltimeterBarometerFeet                        Altitude `json:"alt_baro" ap:"AircraftBarometerAltitudeFeet"`
		AltimeterGeometricFeet                        float64  `json:"alt_geom" ap:"AircraftAltitudeFeet"`
		GroundSpeedKnots                              float64  `json:"gs"`
		TrueGroundTrack                               float64  `json:"track"`
		AltimeterBarometerRateOfChangeFeet            int64    `json:"baro_rate"`
		Squawk                                        string   `json:"squawk"`
		Emergency                                     string   `json:"emergency"`
		EmitterCategory                               string   `json:"category"`
		NavAltimeterSettingHPa                        float64  `json:"nav_qnh"`
		NavAltitudeMCP                                float64  `json:"nav_altitude_mcp"`
		Latitude                                      float64  `json:"lat"`
		Longitude                                     float64  `json:"lon"`
		NavigationIntegrityCategory                   float64  `json:"nic"`
		RadiusOfContainment                           float64  `json:"rc"`
		SecondsSincePositionUpdated                   float64  `json:"seen_pos"`
		Version                                       float64  `json:"version"`
		NavigationIntegrityCategoryBarometricAltitude float64  `json:"nic_baro"`
		NavigationalPositionAccuracy                  float64  `json:"nac_p"`
		NavigationalVelocityAccuracy                  float64  `json:"nac_v"`
		SourceIntegrityLevel                          float64  `json:"sil"`
		SourceIntegrityLevelType                      string   `json:"sil_type"`
		GeometricVerticalAccuracy                     float64  `json:"gva"`
		SystemDesignAssurance                         float64  `json:"sda"`
		FlightStatusAlert                             float64  `json:"alert"`
		SpecialPositionIdentification                 float64  `json:"spi"`
		MLAT                                          []any    `json:"mlat"`
		TISB                                          []any    `json:"tisb"`
		AircraftTotalModeSMessages                    int64    `json:"messages"`
		SecondsSinceLastMessage                       float64  `json:"seen"`
		RSSISignalPowerdB                             float64  `json:"rssi"`
	} `json:"ac"`
	Message              string `json:"msg"`
	APITimestamp         int64  `json:"now"`
	TotalAircraftResults int64  `json:"total"`
	CacheTime            int64  `json:"ctime"`
	ServerProcessingTime int64  `json:"ptime"`
}

// Position asks for one aircraft, kind being "icao" or "registration".
func (a ADSBExchangeAnnotator) Position(s *core.Store, kind, id string) (ac SingleAircraftPosition, source map[string]json.RawMessage, err error) {
	req, err := core.NewRequest("GET", fmt.Sprintf(Adsbapiv2, fmt.Sprintf("%s/%s/", kind, url.PathEscape(id))), nil)
	if err != nil {
		return ac, nil, err
	}
	req.Header.Add(adsbapikeyheader, a.APIKey)

	log.Debug(core.Aside("%s: making call to ads-b exchange", a.Name()))
	var raw struct {
		Aircraft []map[string]json.RawMessage `json:"ac"`
	}
	pace := core.LimiterFor(s, req.URL.Scheme+"://"+req.URL.Host)
	_, err = core.Lookup{
		Req: req, Lifetime: core.PositionLifetime, NothingLifetime: core.UnseenLifetime,
		Gate: func() error { return pace.Wait(0, 0) },
	}.Get(s, func(body []byte) error {
		if err := json.Unmarshal(body, &ac); err != nil {
			return err
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			return err
		}
		if len(raw.Aircraft) == 0 {
			return core.ErrNothing
		}
		return nil
	})
	if err != nil {
		pace.Failed(err)
		var status *core.StatusError
		if errors.As(err, &status) && (status.Code == http.StatusUnauthorized || status.Code == http.StatusForbidden) {
			err = fmt.Errorf("%w, check APIKey", err)
		}
		return ac, nil, err
	}
	if len(raw.Aircraft) > 0 {
		// Every entry writes the same common fields, so keep only the first.
		ac.Aircraft, source = ac.Aircraft[:1], raw.Aircraft[0]
		ac.Aircraft[0].FlightNumber = strings.TrimSpace(ac.Aircraft[0].FlightNumber)
	}

	return ac, source, nil
}

func (a ADSBExchangeAnnotator) Annotate(s *core.Store, m core.APMessage) (core.APMessage, error) {
	tailcode := core.OutboundID(core.GetAPMessageCommonFieldAsString(m, "TailCode"))
	icao := core.ICAOAddress(core.GetAPMessageCommonFieldAsString(m, "ICAO"))
	if tailcode == "" && icao == "" {
		log.Debug(core.Note("%s: did not find a tail code or ICAO address in message, this is normal.", a.Name()))
		return m, nil
	}
	var pos SingleAircraftPosition
	var source map[string]json.RawMessage
	var err error
	if icao != "" {
		pos, source, err = a.Position(s, "icao", icao)
	}
	if err == nil && len(pos.Aircraft) == 0 && tailcode != "" {
		pos, source, err = a.Position(s, "registration", tailcode)
	}
	if err != nil {
		// A reply that does not wholly fit is partly read.
		for _, ac := range pos.Aircraft {
			core.NoteIdentities(m, core.Identity{Tail: ac.AircraftTailCode, Flight: ac.FlightNumber, ICAO: ac.HexCode})
		}
		return m, core.QuietRateLimit(a.Name(), fmt.Errorf("error finding aircraft position: %w", err))
	}
	if len(pos.Aircraft) == 0 {
		log.Info(core.Note("%s: no aircraft were returned from ADS-B API, response message was: %s", a.Name(), pos.Message))
		return m, nil
	}
	// The service's "now" is in milliseconds; every other time is in seconds.
	pos.APITimestamp /= 1000
	apm := core.FormatAsAPMessage(pos, a.Name())
	dropAbsent(apm, reflect.TypeOf(pos.Aircraft).Elem(), a.Name()+".Aircraft.[0]", source)
	position, positionErr := positionFields(a.Name(), a.ReferenceGeolocation, pos.Aircraft[0].Latitude, pos.Aircraft[0].Longitude)
	apm = core.MergeAPMessages(apm, position)
	core.MergeAPMessages(apm, core.MakeMapLinks(a.Name(), "", pos.Aircraft[0].HexCode, pos.Aircraft[0].Latitude, pos.Aircraft[0].Longitude))
	core.AddOldNames(apm)
	core.SelectAnnotated(m, apm, a.SelectedFields)
	return apm, positionErr
}

func (a ADSBExchangeAnnotator) Configured() bool {
	return a.APIKey != ""
}
