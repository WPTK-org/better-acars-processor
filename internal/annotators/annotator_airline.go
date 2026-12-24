package annotators

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/data"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

type airline struct{ name, ICAO, IATA string }

type airlineData struct {
	ByICAO map[string]airline
	ByIATA map[string][]airline
}

type AirlineKey struct{}

// LoadAirlines reads the embedded list. A test reads it, so it cannot be
// broken in a build.
func LoadAirlines() airlineData {
	all := airlineData{map[string]airline{}, map[string][]airline{}}
	rows, err := csv.NewReader(bytes.NewReader(data.AirlinesCSV)).ReadAll()
	if err != nil {
		log.Error(core.Attention("unable to read the list of airlines: %s", err))
	}
	for _, row := range rows {
		// Code, Name, ICAO, IATA and two patterns.
		if len(row) < 4 || len(row[2]) != 3 {
			continue
		}
		a := airline{row[1], row[2], row[3]}
		all.ByICAO[a.ICAO] = a
		if a.IATA != "" {
			all.ByIATA[a.IATA] = append(all.ByIATA[a.IATA], a)
		}
	}
	return all
}

// PreferredAirline settles the codes that a well-known airline shares with its
// subsidiaries or with others.
func PreferredAirline(iata string) (icao string, ok bool) {
	icao, ok = map[string]string{
		"BA": "BAW", "CA": "CCA", "CZ": "CSN", "JL": "JAL", "LH": "DLH",
		"MH": "MAS", "MQ": "ENY", "MU": "CES", "OH": "JIA", "QF": "QFA",
		"SQ": "SIA", "TR": "TGW", "U2": "EZY", "XP": "VXP", "YX": "RPA",
	}[iata]
	return icao, ok
}

// A flight number: an airline's ICAO code (DAL) or IATA code (DL, B6), then up
// to four digits and perhaps letters. ACARS pads the number with zeros.
var flightNumberForm = regexp.MustCompile(`^([A-Z]{3}|[A-Z]{2}|[A-Z][0-9]|[0-9][A-Z])([0-9]{1,4}[A-Z]{0,2})$`)

// A US registration, such as N999AP, which can read as a flight of airline N9.
// shortcut: it also rejects a flight of an airline whose IATA code is N and a
// digit other than 0, when nothing but digits and two letters follow. Accept
// those if one turns up.
var usRegistrationForm = regexp.MustCompile(`^N[1-9]([0-9]{0,4}|[0-9]{0,3}[A-HJ-NP-Z]|[0-9]{0,2}[A-HJ-NP-Z]{2})$`)

// userAirlineCodes is the user's choices of ICAO code for IATA codes, in upper
// case, of every Airline annotator that is on.
func userAirlineCodes(annotators ...AirlineAnnotator) map[string]string {
	codes := map[string]string{}
	for _, a := range annotators {
		if a.Enabled {
			for iata, icao := range a.Codes {
				codes[strings.ToUpper(iata)] = strings.ToUpper(icao)
			}
		}
	}
	return codes
}

// chosenIATA is the IATA codes for which the user chose icao, in order.
func chosenIATA(codes map[string]string, icao string) (chosen []string) {
	for iata, choice := range codes {
		if choice == icao {
			chosen = append(chosen, iata)
		}
	}
	slices.Sort(chosen)
	return chosen
}

// AirlineFields are what a flight number says about its airline.
type AirlineFields struct {
	AirlineName      string `ap:"AirlineName"`
	AirlineICAO      string
	AirlineIATA      string
	FlightNumberICAO string `ap:"FlightNumberICAO"`
	FlightNumberIATA string `ap:"FlightNumberIATA"`
}

// FlightForms gives a flight number in both its forms, as far as the airline's
// code is known. codes are the user's choices, IATA to ICAO, in upper case.
// Decoders may put the aircraft's registration where the flight number goes,
// which gives nothing: tail is the message's, if it has one.
func FlightForms(s *core.Store, flight, tail string, codes map[string]string) (out AirlineFields) {
	flight = strings.ToUpper(strings.TrimSpace(flight))
	parts := flightNumberForm.FindStringSubmatch(flight)
	if parts == nil || usRegistrationForm.MatchString(flight) ||
		core.NormalizeAircraftRegistration(flight) == core.NormalizeAircraftRegistration(tail) {
		return out
	}
	prefix, number := parts[1], strings.TrimLeft(parts[2], "0")
	if number == "" || number[0] > '9' {
		number = "0" + number
	}
	data := core.Keep(s, AirlineKey{}, LoadAirlines)
	var a airline
	if len(prefix) == 3 {
		a = data.ByICAO[prefix]
		// Of several choices the airline's own code, or else the first by letter.
		if chosen := chosenIATA(codes, prefix); len(chosen) > 0 && !slices.Contains(chosen, a.IATA) {
			a.IATA = chosen[0]
		}
		a.ICAO = prefix
		if a.name == "" && a.IATA == "" {
			return out
		}
	} else {
		icao, chosen := codes[prefix]
		if !chosen {
			icao, chosen = PreferredAirline(prefix)
		}
		switch list := data.ByIATA[prefix]; {
		case chosen:
			a = data.ByICAO[icao]
			a.ICAO, a.IATA = icao, prefix
		case len(list) == 1:
			a = list[0]
		default:
			return out
		}
	}
	out = AirlineFields{AirlineName: a.name, AirlineICAO: a.ICAO, AirlineIATA: a.IATA, FlightNumberICAO: a.ICAO + number}
	if a.IATA != "" {
		out.FlightNumberIATA = a.IATA + number
	}
	return out
}

type AirlineAnnotator struct {
	// Add the airline's name and the flight number in both forms (DL42 and DAL42), from a list built into the program.
	Enabled bool `json:",omitempty" jsonschema:"required" default:"true"`
	// Your choice of ICAO code for an IATA code that several airlines use, or one the list lacks, such as ZZ: ZZZ.
	Codes map[string]string `json:",omitempty"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a AirlineAnnotator) Info() core.ModuleInfo {
	info := core.ModuleInfo{
		Block:    "Airline",
		Required: []string{"Enabled"},
		Fields:   []core.FieldSetting{{Name: "SelectedFields", Fields: a.SelectedFields}},
	}
	for iata, icao := range a.Codes {
		if len(iata) != 2 || len(icao) != 3 || !flightNumberForm.MatchString(strings.ToUpper(icao)+"1") {
			info.Problems = append(info.Problems, fmt.Errorf("%s: Codes: %q: %q is not a two character IATA code and a three letter ICAO code", info.Block, iata, icao))
		}
	}
	return info
}

func (a AirlineAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a AirlineAnnotator) Configured() bool {
	return a.Enabled
}

func (a AirlineAnnotator) GetDefaultFields() []string {
	return core.FieldNames(a.Name(), a.Samples()...)
}

func (a AirlineAnnotator) Samples() []any {
	return []any{AirlineFields{}}
}

func (a AirlineAnnotator) Annotate(s *core.Store, m core.APMessage) (core.APMessage, error) {
	forms := FlightForms(s, core.GetAPMessageCommonFieldAsString(m, "FlightNumber"),
		core.GetAPMessageCommonFieldAsString(m, "TailCode"), userAirlineCodes(a))
	if forms == (AirlineFields{}) {
		return m, nil
	}
	added := core.FormatAsAPMessage(forms, a.Name())
	for key, value := range added {
		if value == "" {
			delete(added, key)
		}
	}
	core.SelectAnnotated(m, added, a.SelectedFields)
	return core.MergeAPMessages(m, added), nil
}
