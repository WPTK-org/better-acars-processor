package annotators

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

type Tar1090Annotator struct {
	// URL to your tar1090 instance
	URL string `jsonschema:"required,example=http://tar1090/" default:"http://tar1090/" secret:"true" sendsto:"true"`
	// Address of your tar1090 that people reading your messages can open. Set it to add Tar1090Link; URL is never linked.
	PublicURL string `json:",omitempty"`
	// Geolocation to use for distance calculations (LAT,LON).
	ReferenceGeolocation string `default:"35.6244416,139.7753782"`
	// Add Military, Interesting, PIA and LADD from tar1090's aircraft database.
	DatabaseFlags bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a Tar1090Annotator) Info() core.ModuleInfo {
	info := core.ModuleInfo{
		Block:     "Tar1090",
		Required:  []string{"URL"},
		Addresses: []core.TextSetting{{Name: "URL", Value: a.URL}, {Name: "PublicURL", Value: a.PublicURL}},
		Fields:    []core.FieldSetting{{Name: "SelectedFields", Fields: a.SelectedFields}},
	}
	if err := checkReference(info.Block, a.ReferenceGeolocation); err != nil {
		info.Problems = []error{err}
	}
	return info
}

// A pointer, so that the value read from a file replaces the setting.
func (a *Tar1090Annotator) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "URL", Value: &a.URL}}
}

func (a Tar1090Annotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a Tar1090Annotator) GetDefaultFields() []string {
	return core.FieldNames(a.Name(), a.Samples()...)
}

// Samples are empty values of what the annotator reads.
func (a Tar1090Annotator) Samples() []any {
	// One of everything, so that the lists are named too.
	return []any{TJSONAircraft{NavModes: make([]string, 1)}, AircraftPosition{}, core.MapLinks{}, databaseFlags{}}
}

func (a Tar1090Annotator) Configured() bool {
	return a.URL != ""
}

type Tar1090AircraftJSON struct {
	Now      float64         `json:"now,omitempty"`
	Messages int64           `json:"messages,omitempty"`
	Aircraft []TJSONAircraft `json:"aircraft,omitempty"`
}

type TJSONAircraft struct {
	Hex                        string   `json:"hex,omitempty"`
	Type                       string   `json:"type,omitempty"`
	Callsign                   string   `json:"flight,omitempty"`
	Registration               string   `json:"r,omitempty"`
	AircraftType               string   `json:"t,omitempty"`
	AircraftDescription        string   `json:"desc,omitempty"`
	AircraftOwnerOperator      string   `json:"ownOp,omitempty"`
	AircraftManufactureYear    string   `json:"year,omitempty"`
	AltimeterBarometerFeet     Altitude `json:"alt_baro,omitempty" ap:"AircraftBarometerAltitudeFeet"`
	AltimeterBarometerRateFeet float64  `json:"baro_rate,omitempty" ap:"AircraftBarometerAltitudeRateFeet"`
	Squawk                     string   `json:"squawk,omitempty"`
	Emergency                  string   `json:"emergency,omitempty"`
	NavQNH                     float64  `json:"nav_qnh,omitempty"`
	NavAltitudeMCP             int64    `json:"nav_altitude_mcp,omitempty"`
	NavModes                   []string `json:"nav_modes,omitempty"`

	AltimeterGeometricFeet       float64 `json:"alt_geom,omitempty" ap:"AircraftAltitudeFeet"`
	GroundSpeedKnots             float64 `json:"gs,omitempty"`
	Track                        float64 `json:"track,omitempty"`
	Category                     string  `json:"category,omitempty"`
	Latitude                     float64 `json:"lat,omitempty"`
	Longitude                    float64 `json:"lon,omitempty"`
	NavigationIntegrityCategory  int64   `json:"nic,omitempty"`
	RadiusOfContainment          int64   `json:"rc,omitempty"`
	SeenPosition                 float64 `json:"seen_pos,omitempty"`
	DistanceFromReceiverNm       float64 `json:"r_dst,omitempty"`
	DirectionFromReceiverDegrees float64 `json:"r_dir,omitempty"`
	Version                      int64   `json:"version,omitempty"`
	NICBarometric                int64   `json:"nic_baro,omitempty"`
	NACP                         int64   `json:"nac_p,omitempty"`
	NACV                         int64   `json:"nac_v,omitempty"`
	SIL                          int64   `json:"sil,omitempty"`
	SILType                      string  `json:"sil_type,omitempty"`
	Alert                        int64   `json:"alert,omitempty"`
	SPI                          int64   `json:"spi,omitempty"`
	GVA                          int64   `json:"gva,omitempty"`
	SDA                          int64   `json:"sda,omitempty"`
	// TODO
	// MLAT                         []struct {
	// } `json:"mlat,omitempty"`
	// TISB []struct {
	// } `json:"tisb,omitempty"`
	MessageCount       int64   `json:"messages,omitempty"`
	Seen               float64 `json:"seen,omitempty"`
	RSSISignalPowerdBm float64 `json:"rssi,omitempty"`
}

type snapshotKey struct{}

// tarEntry is one aircraft of a list, as far as it is matched on.
type tarEntry struct {
	hex, registration string
	raw               json.RawMessage
	// Set for one that does not fit: what could be read of its names. It is
	// never matched, only hidden.
	unfit *core.Identity
}

// readEntries reads a list of aircraft, one at a time: one that does not fit
// must not hide the others.
func readEntries(annotator string, list []json.RawMessage) []tarEntry {
	entries := make([]tarEntry, 0, len(list))
	for _, raw := range list {
		var found TJSONAircraft
		err := json.Unmarshal(raw, &found)
		entry := tarEntry{hex: found.Hex, registration: core.NormalizeAircraftRegistration(found.Registration), raw: raw}
		if err != nil {
			log.Debug(core.Aside("%s: skipping an aircraft: %s", annotator, err))
			entry.unfit = &core.Identity{Tail: found.Registration, Flight: found.Callsign, ICAO: found.Hex, Owner: found.AircraftOwnerOperator}
		}
		entries = append(entries, entry)
	}
	return entries
}

// matchAircraft finds an aircraft in a list by ICAO address or, failing that,
// by registration. Either may be empty. source is nil if it is not there. An
// entry of this aircraft that does not fit is noted in m.
func matchAircraft(m core.APMessage, entries []tarEntry, icao, reg string) (aircraft TJSONAircraft, source map[string]json.RawMessage, err error) {
	reg = core.NormalizeAircraftRegistration(reg)
	var match json.RawMessage
	for _, entry := range entries {
		if entry.unfit != nil {
			if icao != "" && strings.EqualFold(entry.hex, icao) || reg != "" && entry.registration == reg {
				core.NoteIdentities(m, *entry.unfit)
			}
			continue
		}
		if icao != "" && strings.EqualFold(entry.hex, icao) {
			match = entry.raw
			break
		}
		// An empty value would match every aircraft without one.
		if match == nil && reg != "" && entry.registration == reg {
			match = entry.raw
		}
	}
	if match == nil {
		return aircraft, nil, nil
	}
	if err := json.Unmarshal(match, &aircraft); err != nil {
		return aircraft, nil, err
	}
	if err := json.Unmarshal(match, &source); err != nil {
		return aircraft, nil, err
	}
	useLastPosition(&aircraft, source)
	aircraft.Callsign = strings.TrimSpace(aircraft.Callsign)
	return aircraft, source, nil
}

// Snapshot is tar1090's list of aircraft, read at most once a second.
func (a Tar1090Annotator) Snapshot(s *core.Store) ([]tarEntry, error) {
	address, err := url.Parse(a.URL)
	if err != nil {
		return nil, core.RedactError(err)
	}
	address = address.JoinPath("data", "aircraft.json")
	cache := core.Keep(s, snapshotKey{}, core.NewTTLCache[[]tarEntry])
	key := address.String()
	if entries, ok := cache.Get(key); ok {
		return entries, nil
	}
	query := address.Query()
	query.Set("_", strconv.FormatInt(time.Now().Unix(), 10)) // defeats caches
	address.RawQuery = query.Encode()
	req, err := core.NewRequest("GET", address.String(), nil)
	if err != nil {
		return nil, err
	}

	pace := core.LimiterFor(s, key)
	if err := pace.Wait(0, 0); err != nil {
		return nil, err
	}
	log.Debug(core.Aside("%s: making call to tar1090", a.Name()))
	body, _, err := core.DoRequest(req, core.AircraftJSONLimit)
	if err != nil {
		pace.Failed(err)
		return nil, err
	}
	var feed struct {
		Aircraft []json.RawMessage `json:"aircraft"`
	}
	if err := json.Unmarshal(body, &feed); err != nil {
		return nil, err
	}
	entries := readEntries(a.Name(), feed.Aircraft)
	cache.Put(key, entries, core.Tar1090Lifetime)
	return entries, nil
}

// SingleAircraftQuery finds an aircraft in tar1090's list, as matchAircraft
// does. Neither value is sent to tar1090.
func (a Tar1090Annotator) SingleAircraftQuery(s *core.Store, m core.APMessage, icao, reg string) (aircraft TJSONAircraft, source map[string]json.RawMessage, err error) {
	if icao == "" && core.NormalizeAircraftRegistration(reg) == "" {
		return aircraft, nil, nil
	}
	entries, err := a.Snapshot(s)
	if err != nil {
		return aircraft, nil, err
	}
	aircraft, source, err = matchAircraft(m, entries, icao, reg)
	if source == nil && err == nil {
		log.Debug(core.Aside("%s: aircraft not found", a.Name()))
	}
	return aircraft, source, err
}

// useLastPosition fills in a position tar1090 has moved to lastPosition after a
// minute, unless it is too old to say where the aircraft is: tar1090 keeps it for
// 14 days. SeenPosition then gives its age in seconds.
func useLastPosition(aircraft *TJSONAircraft, source map[string]json.RawMessage) {
	if source["lat"] != nil || source["lon"] != nil {
		return
	}
	var last map[string]json.RawMessage
	if json.Unmarshal(source["lastPosition"], &last) != nil || last["lat"] == nil || last["lon"] == nil {
		return
	}
	var age float64
	if json.Unmarshal(last["seen_pos"], &age) != nil || age > core.PositionMaxAge.Seconds() {
		return
	}
	// The keys of lastPosition are the same as the aircraft's own.
	if json.Unmarshal(source["lastPosition"], aircraft) != nil {
		return
	}
	source["lat"], source["lon"], source["seen_pos"] = last["lat"], last["lon"], last["seen_pos"]
}

func (a Tar1090Annotator) Annotate(s *core.Store, m core.APMessage) (core.APMessage, error) {
	tailcode := core.GetAPMessageCommonFieldAsString(m, "TailCode")
	icao := core.GetAPMessageCommonFieldAsString(m, "ICAO")
	if tailcode == "" && icao == "" {
		log.Debug(core.Aside("%s: did not find a tail code or ICAO address in message, this is not unusual", a.Name()))
		return m, nil
	}
	aircraftInfo, source, err := a.SingleAircraftQuery(s, m, icao, tailcode)
	if errors.Is(err, core.ErrRateLimited) {
		log.Debug(core.Aside("%s: tar1090 failed a moment ago, skipping it", a.Name()))
		return m, nil
	}
	if err != nil {
		return m, fmt.Errorf("error finding aircraft position from tar1090: %w", err)
	}
	// Not found: add nothing, so that an earlier annotator's data stays.
	if source == nil {
		return m, nil
	}

	// Create AP Messages from the API response and the position calculated
	// from it, then merge them.
	acinfo := core.FormatAsAPMessage(aircraftInfo, a.Name())
	dropAbsent(acinfo, reflect.TypeFor[TJSONAircraft](), a.Name(), source)
	position, err := positionFields(a.Name(), a.ReferenceGeolocation, aircraftInfo.Latitude, aircraftInfo.Longitude)

	// Select among what was added here, then merge with the main AP Message
	added := core.MergeAPMessages(acinfo, position)
	core.MergeAPMessages(added, core.MakeMapLinks(a.Name(), a.PublicURL, aircraftInfo.Hex, aircraftInfo.Latitude, aircraftInfo.Longitude))
	core.AddOldNames(added)
	if a.DatabaseFlags {
		core.MergeAPMessages(added, databaseFlagFields(a.Name(), source))
	}
	core.SelectAnnotated(m, added, a.SelectedFields)
	return core.MergeAPMessages(m, added), err
}
