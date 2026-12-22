package filters_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestListFilters(t *testing.T) {
	p := core.ACARSProcessorPrefix
	m := core.APMessage{p + "TailCode": "G-ABCD", p + "FlightNumber": "XY0042", p + "StationId": "Made-Up1", p + "Label": "H1"}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"tail listed, other spelling": {Filter: filters.BuiltinFilter{TailCodes: []string{"N1", "gabcd"}}, M: m, Want: false},
		"tail not listed":             {Filter: filters.BuiltinFilter{TailCodes: []string{"N1"}}, M: m, Want: true},
		"tail missing":                {Filter: filters.BuiltinFilter{TailCodes: []string{"N1"}}, M: core.APMessage{}, Want: true},
		"tail excluded":               {Filter: filters.BuiltinFilter{ExcludeTailCodes: []string{" g-abcd "}}, M: m, Want: true},
		"tail not excluded":           {Filter: filters.BuiltinFilter{ExcludeTailCodes: []string{"N1"}}, M: m, Want: false},
		"missing is not excluded":     {Filter: filters.BuiltinFilter{ExcludeTailCodes: []string{"N1"}}, M: core.APMessage{}, Want: false},
		"flight listed":               {Filter: filters.BuiltinFilter{FlightNumbers: []string{"xy0042"}}, M: m, Want: false},
		"flight excluded":             {Filter: filters.BuiltinFilter{ExcludeFlightNumbers: []string{"XY0042"}}, M: m, Want: true},
		"prefix":                      {Filter: filters.BuiltinFilter{FlightPrefixes: []string{"xy"}}, M: m, Want: false},
		"prefix other":                {Filter: filters.BuiltinFilter{FlightPrefixes: []string{"AB"}}, M: m, Want: true},
		"prefix excluded":             {Filter: filters.BuiltinFilter{ExcludeFlightPrefixes: []string{"XY"}}, M: m, Want: true},
		"station":                     {Filter: filters.BuiltinFilter{StationIDs: []string{"made-up1"}}, M: m, Want: false},
		"station excluded":            {Filter: filters.BuiltinFilter{ExcludeStationIDs: []string{"MADE-UP1"}}, M: m, Want: true},
		"label excluded":              {Filter: filters.BuiltinFilter{ExcludeLabels: []string{"H1"}}, M: m, Want: true},
		"label not excluded":          {Filter: filters.BuiltinFilter{ExcludeLabels: []string{"SA"}}, M: m, Want: false},
		"inverted keep list":          {Filter: filters.BuiltinFilter{TailCodes: []string{"gabcd"}, Invert: true}, M: m, Want: true},
	})
}

func TestEmptyListsAreRefused(t *testing.T) {
	for name, f := range map[string]filters.BuiltinFilter{
		"TailCodes": {TailCodes: []string{}}, "ExcludeLabels": {ExcludeLabels: []string{}},
		"blank term": {FlightPrefixes: []string{" "}},
	} {
		if len(filters.CheckFilter(f)) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}
