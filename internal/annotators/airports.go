package annotators

import (
	"bytes"
	"encoding/csv"
	"strconv"

	"github.com/WPTK-org/better-acars-processor/v3/data"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

type airport struct {
	ICAO, IATA          string
	Name, City, Country string
	Latitude, Longitude float64
	// Large or medium, rather than a small field.
	major bool
}

type airportTable struct{ byICAO, byIATA map[string]airport }

type airportKey struct{}

// loadAirports reads the embedded table. A test reads it, so it cannot be
// broken in a build.
func loadAirports() airportTable {
	table := airportTable{map[string]airport{}, map[string]airport{}}
	rows, err := csv.NewReader(bytes.NewReader(data.AirportsCSV)).ReadAll()
	if err != nil {
		log.Error(core.Attention("unable to read the table of airports: %s", err))
	}
	for _, row := range rows {
		// ICAO, IATA, size, name, municipality, country, latitude, longitude.
		if len(row) != 8 {
			continue
		}
		lat, _ := strconv.ParseFloat(row[6], 64)
		lon, _ := strconv.ParseFloat(row[7], 64)
		a := airport{ICAO: row[0], IATA: row[1], Name: row[3], City: row[4], Country: row[5],
			Latitude: lat, Longitude: lon, major: row[2] != "s"}
		if a.ICAO != "" {
			table.byICAO[a.ICAO] = a
		}
		// The few IATA codes listed twice go to the larger airport.
		if old, ok := table.byIATA[a.IATA]; a.IATA != "" && (!ok || (a.major && !old.major)) {
			table.byIATA[a.IATA] = a
		}
	}
	return table
}

func airports(s *core.Store) airportTable { return core.Keep(s, airportKey{}, loadAirports) }
