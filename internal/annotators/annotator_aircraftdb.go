package annotators

import (
	"bufio"
	"compress/gzip"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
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
var AircraftDBMinAircraft = 100_000

type AircraftDBAnnotator struct {
	// Add the aircraft's registration, type and database flags from the tar1090-db aircraft database, which is downloaded once a week into the reference data folder. It takes about 30 MB of memory (40 with owners), and about 100 MB while it loads. See docs/THIRD_PARTY_DATA.md.
	Enabled bool `json:",omitempty" jsonschema:"required" default:"true"`
	// Also add the owner or operator, which can be a person's name.
	IncludeOwner bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Another address of the file, such as a copy of yours, over https.
	URL string `json:",omitempty" secret:"true" sendsto:"true"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a AircraftDBAnnotator) Info() core.ModuleInfo {
	return core.ModuleInfo{
		Block:     "AircraftDB",
		Required:  []string{"Enabled"},
		Addresses: []core.TextSetting{{Name: "URL", Value: a.URL}},
		Fields:    []core.FieldSetting{{Name: "SelectedFields", Fields: a.SelectedFields}},
	}
}

func (a *AircraftDBAnnotator) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "URL", Value: &a.URL}}
}

func (a AircraftDBAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a AircraftDBAnnotator) Configured() bool {
	return a.Enabled
}

func (a AircraftDBAnnotator) GetDefaultFields() []string {
	return core.FieldNames(a.Name(), a.Samples()...)
}

type AircraftDBFields struct {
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

func (a AircraftDBAnnotator) Samples() []any {
	return []any{AircraftDBFields{}}
}

// One dataset for each address, whatever IncludeOwner says: two would write the
// same copy, and one of them would go on with the old data.
type aircraftDBKey struct{ url string }

func (a AircraftDBAnnotator) Data(s *core.Store) *dataset[RefTable] {
	address := a.URL
	if address == "" {
		address = aircraftDBURL
	}
	return core.Keep(s, aircraftDBKey{address}, func() *dataset[RefTable] {
		// Owners are read if any step wants them; Annotate leaves them out for
		// the others.
		owner := a.IncludeOwner || slices.ContainsFunc(AnnotateSteps(), func(step AnnotateStep) bool {
			return step.AircraftDB.Enabled && step.AircraftDB.IncludeOwner
		})
		return StartDataset(DatasetSource{
			Name: a.Name(), URL: address, CacheName: "aircraft.csv.gz",
			Refresh: 7 * 24 * time.Hour, MaxBytes: aircraftDBMaxBytes,
		}, func(path string) (*RefTable, error) { return ReadAircraftDB(path, owner) })
	})
}

func (a AircraftDBAnnotator) Start(s *core.Store) { a.Data(s) }

// ReadAircraftDB reads tar1090-db's aircraft.csv.gz: lines of
// ICAO;REGISTRATION;TYPE;FLAGS;DESCRIPTION;YEAR;OWNER;
func ReadAircraftDB(path string, owner bool) (*RefTable, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	unpacked, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	table := &RefTable{}
	lines := bufio.NewScanner(&BoundedReader{unpacked, aircraftDBMaxUnpacked})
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
		table.Add(hex, row[1], row[2], row[3], row[4], row[5], name)
	}
	if err := lines.Err(); err != nil {
		return nil, err
	}
	if n := table.Size(); n < AircraftDBMinAircraft {
		return nil, fmt.Errorf("it holds too few aircraft: %d, expected %d or more", n, AircraftDBMinAircraft)
	}
	table.Index()
	return table, nil
}

func (a AircraftDBAnnotator) Annotate(s *core.Store, m core.APMessage) (core.APMessage, error) {
	table := a.Data(s).Get()
	if table == nil {
		return m, nil
	}
	row, hex := table.Find(core.GetAPMessageCommonFieldAsString(m, "ICAO"),
		core.OutboundID(core.GetAPMessageCommonFieldAsString(m, "TailCode")))
	if row == nil {
		return m, nil
	}
	found := AircraftDBFields{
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
	return AddFields(m, found, a.Name(), a.SelectedFields), nil
}

// AddFields adds what an annotator found, without the values that are empty.
func AddFields(m core.APMessage, found any, annotator string, selected []string) core.APMessage {
	added := core.FormatAsAPMessage(found, annotator)
	for key, value := range added {
		if value == "" {
			delete(added, key)
		}
	}
	core.SelectAnnotated(m, added, selected)
	return core.MergeAPMessages(m, added)
}
