package annotators

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

func TestEmbeddedAirports(t *testing.T) {
	table := airports(core.NewStore())
	if len(table.byICAO) < 10000 || len(table.byIATA) < 7000 {
		t.Fatalf("%d ICAO and %d IATA codes", len(table.byICAO), len(table.byIATA))
	}
	for icao, iata := range map[string]string{"KJFK": "JFK", "EGLL": "LHR", "RJTT": "HND", "YSSY": "SYD"} {
		a := table.byICAO[icao]
		if a.IATA != iata || table.byIATA[iata].ICAO != icao || a.Name == "" || a.Latitude == 0 {
			t.Errorf("%s: %+v", icao, a)
		}
	}
}
