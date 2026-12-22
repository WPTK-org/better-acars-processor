package main

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	log "github.com/sirupsen/logrus"
)

// A file larger than this is not a list of ground stations.
const groundStationFileLimit = 4 << 20

type GroundStationAnnotator struct {
	// A file of yours that names VDL2 ground stations: lines of ADDRESS,NAME, such as 10A1B2,Newark. The annotator adds the name of the station a message was sent to. It reads the VDLM2Message.VDL2.AVLC.Destination fields, so keep those if VDLM2 has SelectedFields. A relative path starts at the config file's folder.
	File string `json:",omitempty" jsonschema:"required" default:"ground-stations.csv"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a GroundStationAnnotator) info() moduleInfo {
	info := moduleInfo{
		block:    "GroundStation",
		required: []string{"File"},
		fields:   []fieldSetting{{"SelectedFields", a.SelectedFields}},
	}
	// A file that is not there yet is only warned about at the start.
	if a.File != "" && exists(a.path()) {
		if _, err := readGroundStations(a.path()); err != nil {
			info.problems = append(info.problems, fmt.Errorf("GroundStation: %w", err))
		}
	}
	return info
}

func (a GroundStationAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a GroundStationAnnotator) Configured() bool {
	return a.File != ""
}

func (a GroundStationAnnotator) GetDefaultFields() []string {
	return fieldNames(a.Name(), a.samples()...)
}

type groundStationFields struct {
	Address string
	Name    string `ap:"GroundStationName"`
}

func (a GroundStationAnnotator) samples() []any {
	return []any{groundStationFields{}}
}

func (a GroundStationAnnotator) path() string {
	if filepath.IsAbs(a.File) {
		return a.File
	}
	return filepath.Join(filepath.Dir(configFilePath), a.File)
}

// readGroundStations reads ADDRESS,NAME lines. Lines starting with # and a
// first line of column names are skipped.
func readGroundStations(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		var pathError *fs.PathError
		if errors.As(err, &pathError) {
			err = pathError.Err
		}
		return nil, fmt.Errorf("cannot read File: %w", err)
	}
	defer func() { _ = f.Close() }()
	r := csv.NewReader(&boundedReader{f, groundStationFileLimit})
	r.Comment, r.FieldsPerRecord, r.TrimLeadingSpace = '#', -1, true
	stations := map[string]string{}
	for first := true; ; first = false {
		row, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("cannot read File: %w", err)
		}
		var address, name string
		if len(row) > 1 {
			// A file saved by a spreadsheet may start with a byte order mark.
			address, name = icaoAddress(strings.TrimPrefix(row[0], "\ufeff")), strings.TrimSpace(row[1])
		}
		if address == "" || name == "" {
			if first {
				continue
			}
			line, _ := r.FieldPos(0)
			return nil, fmt.Errorf("line %d of File is not a six digit hex address and a name", line)
		}
		stations[address] = name
	}
	return stations, nil
}

type groundStationKey struct{ path string }

func (a GroundStationAnnotator) stations(s *store) map[string]string {
	return keep(s, groundStationKey{a.path()}, func() map[string]string {
		stations, err := readGroundStations(a.path())
		if err != nil {
			log.Warn(Attention("%s: %s", a.Name(), err))
		}
		return stations
	})
}

func (a GroundStationAnnotator) start(s *store) { a.stations(s) }

func (a GroundStationAnnotator) Annotate(s *store, m APMessage) (APMessage, error) {
	const destination = "VDLM2Message.VDL2.AVLC.Destination."
	if kind, _ := m[destination+"Type"].(string); kind != "Ground station" {
		return m, nil
	}
	address, _ := m[destination+"Address"].(string)
	name := a.stations(s)[icaoAddress(address)]
	if name == "" {
		return m, nil
	}
	return addFields(m, groundStationFields{icaoAddress(address), name}, a.Name(), a.SelectedFields), nil
}
