package filters

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// A filter that lacks the data it needs cannot decide. FilterOnFailure then
// says what happens, and Invert leaves that answer alone.
func TestMissingDistance(t *testing.T) {
	p := core.ACARSProcessorPrefix
	options := map[string]BuiltinFilter{
		"AboveDistanceNm": {AboveDistanceNm: 10},
		"BelowDistanceNm": {BelowDistanceNm: 10},
		"AboveDistanceMi": {AboveDistanceMi: 10},
		"BelowDistanceMi": {BelowDistanceMi: 10},
	}
	messages := map[string]core.APMessage{
		"absent": {},
		"zero":   {p + "AircraftDistanceNm": 0.0, p + "AircraftDistanceMi": 0.0},
	}
	for option, filter := range options {
		for kind, m := range messages {
			for _, onFailure := range []bool{false, true} {
				for _, invert := range []bool{false, true} {
					f := filter
					f.FilterOnFailure, f.Invert = onFailure, invert
					got, reason, err := f.Filter(nil, m)
					if err != nil || got != onFailure {
						t.Errorf("%s, %s distance, FilterOnFailure %t, Invert %t: filtered = %t (%s, %v)",
							option, kind, onFailure, invert, got, reason, err)
					}
				}
			}
		}
	}
}

func TestDistanceAndInvert(t *testing.T) {
	p := core.ACARSProcessorPrefix
	for name, test := range map[string]struct {
		filter   BuiltinFilter
		distance float64
		want     bool
	}{
		"Nm above, further":          {BuiltinFilter{AboveDistanceNm: 10}, 11, false},
		"Nm above, nearer":           {BuiltinFilter{AboveDistanceNm: 10}, 9, true},
		"Nm below, nearer":           {BuiltinFilter{BelowDistanceNm: 10}, 9, false},
		"Nm below, further":          {BuiltinFilter{BelowDistanceNm: 10}, 11, true},
		"inverted below, nearer":     {BuiltinFilter{BelowDistanceNm: 10, Invert: true}, 9, true},
		"inverted below, further":    {BuiltinFilter{BelowDistanceNm: 10, Invert: true}, 11, false},
		"FilterOnFailure, no effect": {BuiltinFilter{BelowDistanceNm: 10, FilterOnFailure: true}, 9, false},
	} {
		got, reason, err := test.filter.Filter(nil, core.APMessage{p + "AircraftDistanceNm": test.distance})
		if err != nil || got != test.want {
			t.Errorf("%s: filtered = %t (%s, %v), want %t", name, got, reason, err, test.want)
		}
	}
}
