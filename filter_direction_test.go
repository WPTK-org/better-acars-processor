package main

import "testing"

// The direction comes from ACARSProcessor.From, not from the flight number.
func TestDirectionFilters(t *testing.T) {
	yes, no := true, false
	p := ACARSProcessorPrefix
	tower := APMessage{p + "From": "Tower", p + "FlightNumber": "XX0001"}
	aircraft := APMessage{p + "From": "Aircraft", p + "FlightNumber": ""}
	checkFilters(t, map[string]filterCase{
		"FromTower, tower":          {BuiltinFilter{FromTower: &yes}, tower, false},
		"FromTower, aircraft":       {BuiltinFilter{FromTower: &yes}, aircraft, true},
		"FromTower false, tower":    {BuiltinFilter{FromTower: &no}, tower, true},
		"FromTower false, aircraft": {BuiltinFilter{FromTower: &no}, aircraft, false},
		"FromAircraft, aircraft":    {BuiltinFilter{FromAircraft: &yes}, aircraft, false},
		"FromAircraft, tower":       {BuiltinFilter{FromAircraft: &yes}, tower, true},
		"FromAircraft false, air":   {BuiltinFilter{FromAircraft: &no}, aircraft, true},
		"FromAircraft false, tower": {BuiltinFilter{FromAircraft: &no}, tower, false},
		"direction unknown":         {BuiltinFilter{FromAircraft: &yes}, APMessage{}, false},
		"direction unknown, strict": {BuiltinFilter{FromTower: &yes, FilterOnFailure: true}, APMessage{}, true},
	})
}
