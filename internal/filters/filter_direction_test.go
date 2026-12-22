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
	tower := core.APMessage{p + "From": "Tower", p + "FlightNumber": "XX0001"}
	aircraft := core.APMessage{p + "From": "Aircraft", p + "FlightNumber": ""}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"FromTower, tower":          {Filter: filters.BuiltinFilter{FromTower: &yes}, M: tower, Want: false},
		"FromTower, aircraft":       {Filter: filters.BuiltinFilter{FromTower: &yes}, M: aircraft, Want: true},
		"FromTower false, tower":    {Filter: filters.BuiltinFilter{FromTower: &no}, M: tower, Want: true},
		"FromTower false, aircraft": {Filter: filters.BuiltinFilter{FromTower: &no}, M: aircraft, Want: false},
		"FromAircraft, aircraft":    {Filter: filters.BuiltinFilter{FromAircraft: &yes}, M: aircraft, Want: false},
		"FromAircraft, tower":       {Filter: filters.BuiltinFilter{FromAircraft: &yes}, M: tower, Want: true},
		"FromAircraft false, air":   {Filter: filters.BuiltinFilter{FromAircraft: &no}, M: aircraft, Want: true},
		"FromAircraft false, tower": {Filter: filters.BuiltinFilter{FromAircraft: &no}, M: tower, Want: false},
		"direction unknown":         {Filter: filters.BuiltinFilter{FromAircraft: &yes}, M: core.APMessage{}, Want: false},
		"direction unknown, strict": {Filter: filters.BuiltinFilter{FromTower: &yes, FilterOnFailure: true}, M: core.APMessage{}, Want: true},
	})
}
