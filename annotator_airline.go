package main

import (
	"bytes"
	_ "embed"
	"encoding/csv"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	log "github.com/sirupsen/logrus"
)

// The airlines of Virtual Radar Server's standing data (CC0), see
// THIRD_PARTY_DATA.md for the commit it was taken from.
//
//go:embed data/vrs/airlines.csv
var airlinesCSV []byte

type airline struct{ name, icao, iata string }

type airlineData struct {
	byICAO map[string]airline
	byIATA map[string][]airline
}

type airlineKey struct{}

// loadAirlines reads the embedded list. A test reads it, so it cannot be
// broken in a build.
func loadAirlines() airlineData {
	data := airlineData{map[string]airline{}, map[string][]airline{}}
	rows, err := csv.NewReader(bytes.NewReader(airlinesCSV)).ReadAll()
	if err != nil {
		log.Error(Attention("unable to read the list of airlines: %s", err))
	}
	for _, row := range rows {
		// Code, Name, ICAO, IATA and two patterns.
		if len(row) < 4 || len(row[2]) != 3 {
			continue
		}
		a := airline{row[1], row[2], row[3]}
		data.byICAO[a.icao] = a
		if a.iata != "" {
			data.byIATA[a.iata] = append(data.byIATA[a.iata], a)
		}
	}
	return data
}

// preferredAirline settles the codes that a well-known airline shares with its
// subsidiaries or with others.
func preferredAirline(iata string) (icao string, ok bool) {
	icao, ok = map[string]string{
		"BA": "BAW", "JL": "JAL", "LH": "DLH", "MQ": "ENY", "OH": "JIA",
		"QF": "QFA", "U2": "EZY", "XP": "VXP", "YX": "RPA",
	}[iata]
	return icao, ok
}

// A flight number: an airline's ICAO code (DAL) or IATA code (DL, B6), then up
// to four digits and perhaps letters. ACARS pads the number with zeros.
var flightNumberForm = regexp.MustCompile(`^([A-Z]{3}|[A-Z]{2}|[A-Z][0-9]|[0-9][A-Z])([0-9]{1,4}[A-Z]{0,2})$`)

// airlineFields are what a flight number says about its airline.
type airlineFields struct {
	AirlineName      string `ap:"AirlineName"`
	AirlineICAO      string
	AirlineIATA      string
	FlightNumberICAO string `ap:"FlightNumberICAO"`
	FlightNumberIATA string `ap:"FlightNumberIATA"`
}

// flightForms gives a flight number in both its forms, as far as the airline's
// code is known. codes are the user's choices, IATA to ICAO, in upper case.
func flightForms(s *store, flight string, codes map[string]string) (out airlineFields) {
	parts := flightNumberForm.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(flight)))
	if parts == nil {
		return out
	}
	prefix, number := parts[1], strings.TrimLeft(parts[2], "0")
	if number == "" || number[0] > '9' {
		number = "0" + number
	}
	data := keep(s, airlineKey{}, loadAirlines)
	var a airline
	if len(prefix) == 3 {
		a = data.byICAO[prefix]
		for iata, icao := range codes {
			if icao == prefix {
				a.iata = iata
			}
		}
		a.icao = prefix
		if a.name == "" && a.iata == "" {
			return out
		}
	} else {
		icao, chosen := codes[prefix]
		if !chosen {
			icao, chosen = preferredAirline(prefix)
		}
		switch list := data.byIATA[prefix]; {
		case chosen:
			a = data.byICAO[icao]
			a.icao, a.iata = icao, prefix
		case len(list) == 1:
			a = list[0]
		default:
			return out
		}
	}
	out = airlineFields{AirlineName: a.name, AirlineICAO: a.icao, AirlineIATA: a.iata, FlightNumberICAO: a.icao + number}
	if a.iata != "" {
		out.FlightNumberIATA = a.iata + number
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

func (a AirlineAnnotator) info() moduleInfo {
	info := moduleInfo{
		block:    "Airline",
		required: []string{"Enabled"},
		fields:   []fieldSetting{{"SelectedFields", a.SelectedFields}},
	}
	for iata, icao := range a.Codes {
		if len(iata) != 2 || len(icao) != 3 || !flightNumberForm.MatchString(strings.ToUpper(icao)+"1") {
			info.problems = append(info.problems, fmt.Errorf("%s: Codes: %q: %q is not a two character IATA code and a three letter ICAO code", info.block, iata, icao))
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
	return fieldNames(a.Name(), a.samples()...)
}

func (a AirlineAnnotator) samples() []any {
	return []any{airlineFields{}}
}

func (a AirlineAnnotator) Annotate(s *store, m APMessage) (APMessage, error) {
	codes := map[string]string{}
	for iata, icao := range a.Codes {
		codes[strings.ToUpper(iata)] = strings.ToUpper(icao)
	}
	forms := flightForms(s, GetAPMessageCommonFieldAsString(m, "FlightNumber"), codes)
	if forms == (airlineFields{}) {
		return m, nil
	}
	added := FormatAsAPMessage(forms, a.Name())
	for key, value := range added {
		if value == "" {
			delete(added, key)
		}
	}
	selectFields(added, a.SelectedFields)
	return MergeAPMessages(m, added), nil
}
