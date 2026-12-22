package main

import "testing"

func TestExpression(t *testing.T) {
	p := ACARSProcessorPrefix
	m := APMessage{p + "MessageText": "made up text", p + "Label": "H1", p + "TailCode": "N1", "Tar1090Annotator.Squawk": "7700"}
	one := func(e string) BuiltinFilter { return BuiltinFilter{Expression: e} }
	checkFilters(t, map[string]filterCase{
		"true":                  {one(`Label == "H1" and Text contains "made"`), m, false},
		"false":                 {one(`Label == "SA" or TailCode == "N2"`), m, true},
		"emergency":             {one(`Emergency`), m, false},
		"fields":                {one(`fields["Tar1090Annotator.Squawk"] == "7700"`), m, false},
		"missing distance":      {one(`DistanceNm < 50`), m, true},
		"missing distance, not": {one(`DistanceNm > 50`), m, true},
		"distance":              {one(`DistanceNm < 50`), APMessage{p + "AircraftDistanceNm": 10.0}, false},
		"inverted":              {BuiltinFilter{Expression: `Label == "H1"`, Invert: true}, m, true},
	})
	// A run that fails follows FilterOnFailure.
	bad := BuiltinFilter{Expression: `int(Text) > 1`, FilterOnFailure: true}
	if dropped, _, err := bad.Filter(nil, m); !dropped || err == nil {
		t.Errorf("dropped %t, %v", dropped, err)
	}
}

func TestExpressionsAreChecked(t *testing.T) {
	for _, bad := range []string{`Label ==`, `Nothing == 1`, `Label`} {
		c := Config{Steps: []ProcessingStep{{Filter: FilterStep{Builtin: BuiltinFilter{Expression: bad}}}}}
		if compileRegexes(c) == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}
