package main

import "testing"

func TestListFilters(t *testing.T) {
	p := ACARSProcessorPrefix
	m := APMessage{p + "TailCode": "G-ABCD", p + "FlightNumber": "XY0042", p + "StationId": "Made-Up1", p + "Label": "H1"}
	checkFilters(t, map[string]filterCase{
		"tail listed, other spelling": {BuiltinFilter{TailCodes: []string{"N1", "gabcd"}}, m, false},
		"tail not listed":             {BuiltinFilter{TailCodes: []string{"N1"}}, m, true},
		"tail missing":                {BuiltinFilter{TailCodes: []string{"N1"}}, APMessage{}, true},
		"tail excluded":               {BuiltinFilter{ExcludeTailCodes: []string{" g-abcd "}}, m, true},
		"tail not excluded":           {BuiltinFilter{ExcludeTailCodes: []string{"N1"}}, m, false},
		"missing is not excluded":     {BuiltinFilter{ExcludeTailCodes: []string{"N1"}}, APMessage{}, false},
		"flight listed":               {BuiltinFilter{FlightNumbers: []string{"xy0042"}}, m, false},
		"flight excluded":             {BuiltinFilter{ExcludeFlightNumbers: []string{"XY0042"}}, m, true},
		"prefix":                      {BuiltinFilter{FlightPrefixes: []string{"xy"}}, m, false},
		"prefix other":                {BuiltinFilter{FlightPrefixes: []string{"AB"}}, m, true},
		"prefix excluded":             {BuiltinFilter{ExcludeFlightPrefixes: []string{"XY"}}, m, true},
		"station":                     {BuiltinFilter{StationIDs: []string{"made-up1"}}, m, false},
		"station excluded":            {BuiltinFilter{ExcludeStationIDs: []string{"MADE-UP1"}}, m, true},
		"label excluded":              {BuiltinFilter{ExcludeLabels: []string{"H1"}}, m, true},
		"label not excluded":          {BuiltinFilter{ExcludeLabels: []string{"SA"}}, m, false},
		"inverted keep list":          {BuiltinFilter{TailCodes: []string{"gabcd"}, Invert: true}, m, true},
	})
}

func TestEmptyListsAreRefused(t *testing.T) {
	for name, f := range map[string]BuiltinFilter{
		"TailCodes": {TailCodes: []string{}}, "ExcludeLabels": {ExcludeLabels: []string{}},
		"blank term": {FlightPrefixes: []string{" "}},
	} {
		if len(checkFilter(f)) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}
