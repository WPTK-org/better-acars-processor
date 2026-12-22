package main

import (
	"reflect"
	"testing"
)

func level(level float64) APMessage {
	return APMessage{ACARSProcessorPrefix + "SignalLeveldB": level}
}

func TestSignalFilters(t *testing.T) {
	strict := BuiltinFilter{AboveSignaldB: new(-20.0), FilterOnFailure: true}
	between := BuiltinFilter{AboveSignaldB: new(-20.0), BelowSignaldB: new(-10.0)}
	checkFilters(t, map[string]filterCase{
		"above, stronger":         {BuiltinFilter{AboveSignaldB: new(-20.0)}, level(-10), false},
		"above, weaker":           {BuiltinFilter{AboveSignaldB: new(-20.0)}, level(-30), true},
		"above, equal":            {BuiltinFilter{AboveSignaldB: new(-20.0)}, level(-20), false},
		"below, weaker":           {BuiltinFilter{BelowSignaldB: new(-10.0)}, level(-30), false},
		"below, stronger":         {BuiltinFilter{BelowSignaldB: new(-10.0)}, level(-5), true},
		"between":                 {between, level(-15), false},
		"outside":                 {between, level(-25), true},
		"no level":                {BuiltinFilter{AboveSignaldB: new(-20.0)}, APMessage{}, false},
		"zero is no level":        {BuiltinFilter{BelowSignaldB: new(-10.0)}, level(0), false},
		"no level, fail filtered": {strict, APMessage{}, true},
	})
}

func TestEmergencyFilter(t *testing.T) {
	yes, no := true, false
	tar := func(emergency, squawk string) APMessage {
		return APMessage{"Tar1090Annotator.Emergency": emergency, "Tar1090Annotator.Squawk": squawk}
	}
	adsb := APMessage{"ADSBExchangeAnnotator.Aircraft.[0].Emergency": "general"}
	want := BuiltinFilter{Emergency: &yes}
	checkFilters(t, map[string]filterCase{
		"declared":             {want, tar("general", "1200"), false},
		"declared, ADS-B":      {want, adsb, false},
		"squawk 7500":          {want, tar("none", "7500"), false},
		"squawk 7600":          {want, tar("", "7600"), false},
		"squawk 7700":          {want, tar("", "7700"), false},
		"normal":               {want, tar("none", "1200"), true},
		"normal wanted":        {BuiltinFilter{Emergency: &no}, tar("none", "1200"), false},
		"emergency not wanted": {BuiltinFilter{Emergency: &no}, tar("none", "7700"), true},
		"no annotator":         {want, APMessage{}, false},
		"aircraft not found":   {want, tar("", ""), false},
		"no annotator, strict": {BuiltinFilter{Emergency: &yes, FilterOnFailure: true}, APMessage{}, true},
	})
}

// Filter() finds an option's function by field name, so every field needs one.
func TestEveryOptionHasAFunction(t *testing.T) {
	settings := map[string]bool{
		"FilterOnFailure": true, "Invert": true, "InvertResult": true,
		// Replaced by their new names when the config loads.
		"AboveSignaldBm": true, "BelowSignaldBm": true,
	}
	typ := reflect.TypeOf(BuiltinFilter{})
	for i := range typ.NumField() {
		field := typ.Field(i)
		if !field.IsExported() || settings[field.Name] {
			continue
		}
		if BuiltinFilterFunctions[field.Name] == nil {
			t.Errorf("%s has no filter function", field.Name)
		}
	}
	for name := range BuiltinFilterFunctions {
		if _, ok := typ.FieldByName(name); !ok {
			t.Errorf("function %s has no option", name)
		}
	}
}

func TestOldSignalNames(t *testing.T) {
	c := loadConfig(t, "testdata/signal-config.yaml")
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
