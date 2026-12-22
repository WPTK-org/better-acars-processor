package filters_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestExpression(t *testing.T) {
	p := core.ACARSProcessorPrefix
	m := core.APMessage{p + "MessageText": "made up text", p + "Label": "H1", p + "TailCode": "N1", "Tar1090Annotator.Squawk": "7700"}
	one := func(e string) filters.BuiltinFilter { return filters.BuiltinFilter{Expression: e} }
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"true":                  {Filter: one(`Label == "H1" and Text contains "made"`), M: m, Want: false},
		"false":                 {Filter: one(`Label == "SA" or TailCode == "N2"`), M: m, Want: true},
		"emergency":             {Filter: one(`Emergency`), M: m, Want: false},
		"fields":                {Filter: one(`fields["Tar1090Annotator.Squawk"] == "7700"`), M: m, Want: false},
		"missing distance":      {Filter: one(`DistanceNm < 50`), M: m, Want: true},
		"missing distance, not": {Filter: one(`DistanceNm > 50`), M: m, Want: true},
		"distance":              {Filter: one(`DistanceNm < 50`), M: core.APMessage{p + "AircraftDistanceNm": 10.0}, Want: false},
		"inverted":              {Filter: filters.BuiltinFilter{Expression: `Label == "H1"`, Invert: true}, M: m, Want: true},
	})
	// A run that fails follows FilterOnFailure.
	bad := filters.BuiltinFilter{Expression: `int(Text) > 1`, FilterOnFailure: true}
	if dropped, _, err := bad.Filter(nil, m); !dropped || err == nil {
		t.Errorf("dropped %t, %v", dropped, err)
	}
}

func TestExpressionsAreChecked(t *testing.T) {
	for _, bad := range []string{`Label ==`, `Nothing == 1`, `Label`} {
		c := config.Config{Steps: []config.ProcessingStep{{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{Expression: bad}}}}}
		if config.CompileRegexes(c) == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}
