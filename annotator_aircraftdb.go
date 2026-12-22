package main

import (
	"bufio"
	"compress/gzip"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"
)

const (
	// The database of tar1090, made from Mictronics'. Neither states a licence
	// for the data, so it is downloaded and never shipped.
	aircraftDBURL = "https://raw.githubusercontent.com/wiedehopf/tar1090-db/csv/aircraft.csv.gz"
	// The file is about 9 MB and 34 MB unpacked.
	aircraftDBMaxBytes    = 64 << 20
	aircraftDBMaxUnpacked = 256 << 20
)

// The fewest aircraft the database may hold: it has some 600,000. Tests lower
// it.
var aircraftDBMinAircraft = 100_000

type AircraftDBAnnotator struct {
	// Add the aircraft's registration, type and database flags from the tar1090-db aircraft database, which is downloaded once a week into the reference data folder. It takes about 30 MB of memory (40 with owners), and about 100 MB while it loads. See THIRD_PARTY_DATA.md.
	Enabled bool `json:",omitempty" jsonschema:"required" default:"true"`
	// Also add the owner or operator, which can be a person's name.
	IncludeOwner bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Another address of the file, such as a copy of yours, over https.
	URL string `json:",omitempty"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a AircraftDBAnnotator) info() moduleInfo {
	return moduleInfo{
		block:     "AircraftDB",
		required:  []string{"Enabled"},
		addresses: []textSetting{{"URL", a.URL}},
		fields:    []fieldSetting{{"SelectedFields", a.SelectedFields}},
	}
}

func (a *AircraftDBAnnotator) secrets() []secretSetting {
	return []secretSetting{{"URL", &a.URL}}
}

func (a AircraftDBAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a AircraftDBAnnotator) Configured() bool {
	return a.Enabled
}

func (a AircraftDBAnnotator) GetDefaultFields() []string {
	return fieldNames(a.Name(), a.samples()...)
}

type aircraftDBFields struct {
	Registration string
	ICAO         string
	TypeCode     string
	Description  string
	Year         string
	Owner        string
	Military     bool
	Interesting  bool
	PIA          bool
	LADD         bool
}

func (a AircraftDBAnnotator) samples() []any {
	return []any{aircraftDBFields{}}
}

// One dataset for each address, whatever IncludeOwner says: two would write the
// same copy, and one of them would go on with the old data.
type aircraftDBKey struct{ url string }

func (a AircraftDBAnnotator) data(s *store) *dataset[refTable] {
	address := a.URL
	if address == "" {
		address = aircraftDBURL
	}
	return keep(s, aircraftDBKey{address}, func() *dataset[refTable] {
		// Owners are read if any step wants them; Annotate leaves them out for
		// the others.
		owner := a.IncludeOwner || slices.ContainsFunc(config.Steps, func(step ProcessingStep) bool {
			return step.Annotate.AircraftDB.Enabled && step.Annotate.AircraftDB.IncludeOwner
		})
		return startDataset(datasetSource{
			name: a.Name(), url: address, cacheName: "aircraft.csv.gz",
			refresh: 7 * 24 * time.Hour, maxBytes: aircraftDBMaxBytes,
		}, func(path string) (*refTable, error) { return readAircraftDB(path, owner) })
	})
}

func (a AircraftDBAnnotator) start(s *store) { a.data(s) }

// readAircraftDB reads tar1090-db's aircraft.csv.gz: lines of
// ICAO;REGISTRATION;TYPE;FLAGS;DESCRIPTION;YEAR;OWNER;
func readAircraftDB(path string, owner bool) (*refTable, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	unpacked, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	table := &refTable{}
	lines := bufio.NewScanner(&boundedReader{unpacked, aircraftDBMaxUnpacked})
	for lines.Scan() {
		row := strings.Split(lines.Text(), ";")
		if len(row) < 7 {
			continue
		}
		hex := hexNumber(row[0])
		// Most lines without a registration or a type only hold a remark.
		if hex == 0 || row[1] == "" && row[2] == "" {
			continue
		}
		name := ""
		if owner {
			name = row[6]
		}
		table.add(hex, row[1], row[2], row[3], row[4], row[5], name)
	}
	if err := lines.Err(); err != nil {
		return nil, err
	}
	if n := table.size(); n < aircraftDBMinAircraft {
		return nil, fmt.Errorf("it holds too few aircraft: %d, expected %d or more", n, aircraftDBMinAircraft)
	}
	table.index()
	return table, nil
}

func (a AircraftDBAnnotator) Annotate(s *store, m APMessage) (APMessage, error) {
	table := a.data(s).get()
	if table == nil {
		return m, nil
	}
	row, hex := table.find(GetAPMessageCommonFieldAsString(m, "ICAO"),
		outboundID(GetAPMessageCommonFieldAsString(m, "TailCode")))
	if row == nil {
		return m, nil
	}
	found := aircraftDBFields{
		Registration: row[0], ICAO: icaoFromNumber(hex), TypeCode: row[1],
		Description: row[3], Year: row[4], Owner: row[5],
	}
	if !a.IncludeOwner {
		found.Owner = ""
	}
	// The flags are written as a row of 0 and 1, in this order.
	for i, flag := range []*bool{&found.Military, &found.Interesting, &found.PIA, &found.LADD} {
		*flag = i < len(row[2]) && row[2][i] == '1'
	}
	return addFields(m, found, a.Name(), a.SelectedFields), nil
}

// addFields adds what an annotator found, without the values that are empty.
func addFields(m APMessage, found any, annotator string, selected []string) APMessage {
	added := FormatAsAPMessage(found, annotator)
	for key, value := range added {
		if value == "" {
			delete(added, key)
		}
	}
	selectAnnotated(m, added, selected)
	return MergeAPMessages(m, added)
}
