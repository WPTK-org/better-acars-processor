package filters_test

import (
	"reflect"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func level(level float64) core.APMessage {
	return core.APMessage{core.ACARSProcessorPrefix + "SignalLeveldB": level}
}

func TestSignalFilters(t *testing.T) {
	strict := filters.BuiltinFilter{AboveSignaldB: new(-20.0), FilterOnFailure: true}
	between := filters.BuiltinFilter{AboveSignaldB: new(-20.0), BelowSignaldB: new(-10.0)}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"above, stronger":         {Filter: filters.BuiltinFilter{AboveSignaldB: new(-20.0)}, M: level(-10), Want: false},
		"above, weaker":           {Filter: filters.BuiltinFilter{AboveSignaldB: new(-20.0)}, M: level(-30), Want: true},
		"above, equal":            {Filter: filters.BuiltinFilter{AboveSignaldB: new(-20.0)}, M: level(-20), Want: false},
		"below, weaker":           {Filter: filters.BuiltinFilter{BelowSignaldB: new(-10.0)}, M: level(-30), Want: false},
		"below, stronger":         {Filter: filters.BuiltinFilter{BelowSignaldB: new(-10.0)}, M: level(-5), Want: true},
		"between":                 {Filter: between, M: level(-15), Want: false},
		"outside":                 {Filter: between, M: level(-25), Want: true},
		"no level":                {Filter: filters.BuiltinFilter{AboveSignaldB: new(-20.0)}, M: core.APMessage{}, Want: false},
		"zero is a level, below":  {Filter: filters.BuiltinFilter{BelowSignaldB: new(-10.0)}, M: level(0), Want: true},
		"zero is a level, above":  {Filter: filters.BuiltinFilter{AboveSignaldB: new(-10.0)}, M: level(0), Want: false},
		"zero, fail filtered":     {Filter: filters.BuiltinFilter{AboveSignaldB: new(-10.0), FilterOnFailure: true}, M: level(0), Want: false},
		"no level, fail filtered": {Filter: strict, M: core.APMessage{}, Want: true},
	})
}

func TestEmergencyFilter(t *testing.T) {
	yes, no := true, false
	tar := func(emergency, squawk string) core.APMessage {
		return core.APMessage{"Tar1090Annotator.Emergency": emergency, "Tar1090Annotator.Squawk": squawk}
	}
	adsb := core.APMessage{"ADSBExchangeAnnotator.Aircraft.[0].Emergency": "general"}
	want := filters.BuiltinFilter{Emergency: &yes}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"declared":             {Filter: want, M: tar("general", "1200"), Want: false},
		"declared, ADS-B":      {Filter: want, M: adsb, Want: false},
		"squawk 7500":          {Filter: want, M: tar("none", "7500"), Want: false},
		"squawk 7600":          {Filter: want, M: tar("", "7600"), Want: false},
		"squawk 7700":          {Filter: want, M: tar("", "7700"), Want: false},
		"normal":               {Filter: want, M: tar("none", "1200"), Want: true},
		"normal wanted":        {Filter: filters.BuiltinFilter{Emergency: &no}, M: tar("none", "1200"), Want: false},
		"emergency not wanted": {Filter: filters.BuiltinFilter{Emergency: &no}, M: tar("none", "7700"), Want: true},
		"no annotator":         {Filter: want, M: core.APMessage{}, Want: false},
		"aircraft not found":   {Filter: want, M: tar("", ""), Want: false},
		"no annotator, strict": {Filter: filters.BuiltinFilter{Emergency: &yes, FilterOnFailure: true}, M: core.APMessage{}, Want: true},
	})
}

// Filter() finds an option's function by field name, so every field needs one.
func TestEveryOptionHasAFunction(t *testing.T) {
	settings := map[string]bool{
		"FilterOnFailure": true, "Invert": true, "InvertResult": true,
		// Replaced by their new names when the config loads.
		"AboveSignaldBm": true, "BelowSignaldBm": true, "FromTower": true,
	}
	typ := reflect.TypeOf(filters.BuiltinFilter{})
	for i := range typ.NumField() {
		field := typ.Field(i)
		if !field.IsExported() || settings[field.Name] {
			continue
		}
		if filters.BuiltinFilterFunctions[field.Name] == nil {
			t.Errorf("%s has no filter function", field.Name)
		}
	}
	for name := range filters.BuiltinFilterFunctions {
		if _, ok := typ.FieldByName(name); !ok {
			t.Errorf("function %s has no option", name)
		}
	}
}

func TestOldSignalNames(t *testing.T) {
	c := testutil.LoadTestConfig(t, testutil.Repo("testdata/signal-config.yaml"))
	for i, want := range [][2]float64{{-20, -10}, {-15, 0}} {
		b := c.Steps[i].Filter.Builtin
		value := func(p *float64) float64 {
			if p == nil {
				return 0
			}
			return *p
		}
		if value(b.AboveSignaldB) != want[0] || value(b.BelowSignaldB) != want[1] || b.AboveSignaldBm != nil || b.BelowSignaldBm != nil {
			t.Errorf("step %d: %+v, want above %v and below %v", i+1, b, want[0], want[1])
		}
	}
}
