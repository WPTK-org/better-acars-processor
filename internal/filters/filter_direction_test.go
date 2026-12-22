package filters_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// The direction comes from ACARSProcessor.From, not from the flight number.
func TestDirectionFilters(t *testing.T) {
	yes, no := true, false
	p := core.ACARSProcessorPrefix
	ground := core.APMessage{p + "From": "Ground station", p + "FlightNumber": "XX0001"}
	aircraft := core.APMessage{p + "From": "Aircraft", p + "FlightNumber": ""}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"FromGroundStation, ground":         {Filter: filters.BuiltinFilter{FromGroundStation: &yes}, M: ground, Want: false},
		"FromGroundStation, aircraft":       {Filter: filters.BuiltinFilter{FromGroundStation: &yes}, M: aircraft, Want: true},
		"FromGroundStation false, ground":   {Filter: filters.BuiltinFilter{FromGroundStation: &no}, M: ground, Want: true},
		"FromGroundStation false, aircraft": {Filter: filters.BuiltinFilter{FromGroundStation: &no}, M: aircraft, Want: false},
		"FromAircraft, aircraft":            {Filter: filters.BuiltinFilter{FromAircraft: &yes}, M: aircraft, Want: false},
		"FromAircraft, ground":              {Filter: filters.BuiltinFilter{FromAircraft: &yes}, M: ground, Want: true},
		"FromAircraft false, air":           {Filter: filters.BuiltinFilter{FromAircraft: &no}, M: aircraft, Want: true},
		"FromAircraft false, ground":        {Filter: filters.BuiltinFilter{FromAircraft: &no}, M: ground, Want: false},
		"direction unknown":                 {Filter: filters.BuiltinFilter{FromAircraft: &yes}, M: core.APMessage{}, Want: false},
		"direction unknown, strict":         {Filter: filters.BuiltinFilter{FromGroundStation: &yes, FilterOnFailure: true}, M: core.APMessage{}, Want: true},
	})
}
