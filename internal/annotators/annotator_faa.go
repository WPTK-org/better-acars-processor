package annotators

import (
	"archive/zip"
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

const (
	// The FAA's releasable aircraft database, refreshed daily. Downloaded, never
	// shipped: see docs/THIRD_PARTY_DATA.md.
	faaURL = "https://registry.faa.gov/database/ReleasableAircraft.zip"
	// The zip is about 70 MB, and its largest file some 200 MB.
	faaMaxBytes    = 256 << 20
	faaMaxUnpacked = 768 << 20
)

// The fewest aircraft with an address a registry file may hold: it has some
// 300,000. Tests lower it.
var FAAMinAircraft = 100_000

type FAAAnnotator struct {
	// Add the make, model and year of US aircraft from the FAA's aircraft registry, which is downloaded once a day into the reference data folder. The data takes about 25 MB of memory (35 with owners), and the program grows by some 65 MB (80) when it loads it. See docs/THIRD_PARTY_DATA.md.
	Enabled bool `json:",omitempty" jsonschema:"required" default:"true"`
	// Also add the registered owner's name, which can be a private person's, and state. Street addresses are never read.
	IncludeOwner bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// A ReleasableAircraft.zip that you keep up to date yourself, read instead of downloading. In December 2026 the FAA's server refused this program's download (403), so set this to a file you fetch in a browser. A relative path starts at the config file's folder.
	File string `json:",omitempty" path:"true"`
	// Another address of the file, over https.
	URL string `json:",omitempty" secret:"true" sendsto:"true"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a FAAAnnotator) Info() core.ModuleInfo {
	return core.ModuleInfo{
		Block:     "FAA",
		Required:  []string{"Enabled"},
		Addresses: []core.TextSetting{{Name: "URL", Value: a.URL}},
		Fields:    []core.FieldSetting{{Name: "SelectedFields", Fields: a.SelectedFields}},
	}
}

func (a *FAAAnnotator) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "URL", Value: &a.URL}}
}

func (a FAAAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a FAAAnnotator) Configured() bool {
	return a.Enabled
}

func (a FAAAnnotator) GetDefaultFields() []string {
	return core.FieldNames(a.Name(), a.Samples()...)
}

type faaFields struct {
	Registration string
	ICAO         string
	Category     string
	Manufacturer string
	Model        string
	Year         string
	State        string
	Owner        string
}

func (a FAAAnnotator) Samples() []any {
	return []any{faaFields{}}
}

// The registry's codes for TYPE AIRCRAFT.
var faaCategories = map[string]string{
	"1": "Glider", "2": "Balloon", "3": "Blimp or dirigible", "4": "Fixed wing single engine",
	"5": "Fixed wing multi engine", "6": "Rotorcraft", "7": "Weight-shift-control",
	"8": "Powered parachute", "9": "Gyroplane", "H": "Hybrid lift", "O": "Other",
}

type faaData struct {
	Table RefTable
	// Manufacturer and model by the registry's code for them.
	models map[string][2]string
}

func (d *faaData) Size() int { return d.Table.addressed() }

// One dataset for each source, whatever IncludeOwner says: two would write the
// same copy, and one of them would go on with the old data.
type faaKey struct{ url, file string }

func (a FAAAnnotator) Data(s *core.Store) *dataset[faaData] {
	address := a.URL
	if address == "" {
		address = faaURL
	}
	file := a.File
	if file != "" && !filepath.IsAbs(file) {
		file = filepath.Join(filepath.Dir(core.ConfigFilePath), file)
	}
	return core.Keep(s, faaKey{address, file}, func() *dataset[faaData] {
		// Owners are read if any step wants them; Annotate leaves them out for
		// the others.
		owner := a.IncludeOwner || slices.ContainsFunc(AnnotateSteps(), func(step AnnotateStep) bool {
			return step.FAA.Enabled && step.FAA.IncludeOwner
		})
		return StartDataset(DatasetSource{
			Name: a.Name(), URL: address, File: file, CacheName: "ReleasableAircraft.zip",
			Refresh: 24 * time.Hour, MaxBytes: faaMaxBytes,
		}, func(path string) (*faaData, error) { return ReadFAA(path, owner) })
	})
}

func (a FAAAnnotator) Start(s *core.Store) { a.Data(s) }

// ReadFAA reads MASTER.txt and ACFTREF.txt of the registry's zip.
func ReadFAA(path string, owner bool) (*faaData, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = archive.Close() }()
	data := &faaData{models: map[string][2]string{}}
	err = readFAAFile(&archive.Reader, "ACFTREF.txt", []string{"CODE", "MFR", "MODEL"}, func(v []string) {
		data.models[strings.Clone(v[0])] = [2]string{strings.Clone(v[1]), strings.Clone(v[2])}
	})
	if err != nil {
		return nil, err
	}
	if len(data.models) == 0 {
		return nil, errors.New("it holds no models")
	}
	// The owner's address is in this file too, and is never read.
	columns := []string{"N-NUMBER", "MFR MDL CODE", "YEAR MFR", "TYPE AIRCRAFT", "MODE S CODE HEX"}
	// Where the owner is says about as much as who it is.
	if owner {
		columns = append(columns, "STATE", "NAME")
	}
	err = readFAAFile(&archive.Reader, "MASTER.txt", columns, func(v []string) {
		if v[0] == "" {
			return
		}
		state, name := "", ""
		if owner {
			state, name = v[5], v[6]
		}
		data.Table.Add(hexNumber(v[4]), "N"+v[0], v[1], v[2], state, v[3], name)
	})
	if err != nil {
		return nil, err
	}
	if n := data.Size(); n < FAAMinAircraft {
		return nil, fmt.Errorf("it holds too few aircraft: %d, expected %d or more", n, FAAMinAircraft)
	}
	data.Table.Index()
	return data, nil
}

// readFAAFile calls row with the named columns of each line of one of the files.
// The values are only good until the next call.
func readFAAFile(archive *zip.Reader, name string, columns []string, row func([]string)) error {
	i := slices.IndexFunc(archive.File, func(f *zip.File) bool { return strings.EqualFold(f.Name, name) })
	if i < 0 {
		return fmt.Errorf("there is no %s in it", name)
	}
	f, err := archive.File[i].Open()
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	// Not encoding/csv: the files quote nothing, and a name may start with a
	// quote, which would swallow the lines that follow.
	lines := bufio.NewScanner(&BoundedReader{f, faaMaxUnpacked})
	if !lines.Scan() {
		return fmt.Errorf("%s: %w", name, cmp.Or(lines.Err(), io.ErrUnexpectedEOF))
	}
	header := strings.Split(lines.Text(), ",")
	at := map[string]int{}
	for i, column := range header {
		// The files start with a byte order mark.
		at[strings.TrimSpace(strings.TrimPrefix(column, "\ufeff"))] = i
	}
	wanted := make([]int, len(columns))
	for i, column := range columns {
		n, ok := at[column]
		if !ok {
			return fmt.Errorf("%s has no column %q", name, column)
		}
		wanted[i] = n
	}
	values := make([]string, len(columns))
	for lines.Scan() {
		record := strings.Split(lines.Text(), ",")
		// A comma within a value moves those after it to other columns.
		if len(record) != len(header) {
			continue
		}
		for i, n := range wanted {
			values[i] = strings.TrimSpace(record[n])
		}
		row(values)
	}
	if err := lines.Err(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func (a FAAAnnotator) Annotate(s *core.Store, m core.APMessage) (core.APMessage, error) {
	data := a.Data(s).Get()
	if data == nil {
		return m, nil
	}
	row, hex := data.Table.Find(core.GetAPMessageCommonFieldAsString(m, "ICAO"),
		core.OutboundID(core.GetAPMessageCommonFieldAsString(m, "TailCode")))
	if row == nil {
		return m, nil
	}
	model := data.models[row[1]]
	if !a.IncludeOwner {
		row[3], row[5] = "", ""
	}
	return AddFields(m, faaFields{
		Registration: row[0], ICAO: icaoFromNumber(hex), Manufacturer: model[0], Model: model[1],
		Year: row[2], State: row[3], Category: faaCategories[row[4]], Owner: row[5],
	}, a.Name(), a.SelectedFields), nil
}
