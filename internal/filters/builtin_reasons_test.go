package filters_test

import (
	"reflect"
	"strings"
	"testing"

	_ "github.com/WPTK-org/better-acars-processor/v3/internal/annotators" // adds the filters on what it annotates
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
)

var p = core.ACARSProcessorPrefix

// Only the option that dropped a message is named: the ones that passed are not.
func TestBuiltinReasonNamesFilteringOption(t *testing.T) {
	f := filters.FilterStep{Builtin: filters.BuiltinFilter{Labels: []string{"H1"}, MinTextLength: 20, Kinds: []string{"ACARS"}}}
	m := core.APMessage{p + "Label": "H1", p + "Kind": "ACARS", p + "MessageText": "MADE UP"}
	var rows []core.TraceRow
	name, filtered, _, err := f.RunTraced(nil, m, core.Sighting{}, &rows)
	if err != nil || !filtered {
		t.Fatalf("filtered %v, error %v", filtered, err)
	}
	if !strings.Contains(name, "MinTextLength") || strings.Contains(name, "Labels") || strings.Contains(name, "Kinds") {
		t.Errorf("the reason is %q, want only MinTextLength", name)
	}
	if len(rows) != 1 || rows[0].Option != "MinTextLength" || rows[0].Result != core.ResultFiltered {
		t.Errorf("rows %+v", rows)
	}
}

// No detail names an option or carries a marker, for any condition.
func TestBuiltinDetailsArePlain(t *testing.T) {
	forbidden := []string{"BuiltinFilter", "_INVERTED_", "INVERTED"}
	for name := range filters.BuiltinFilterFunctions {
		forbidden = append(forbidden, name)
	}
	messages := []core.APMessage{
		{},
		{p + "MessageText": "cat zzzqx bird", p + "Label": "H1", p + "Kind": "ACARS", p + "TailCode": "N00001", p + "From": "Aircraft"},
		{p + "MessageText": "COFFEE AND LAV", p + "FlightNumber": "XX0001", p + "StationId": "ST1", p + "AircraftDistanceNm": 50.0, p + "AircraftDistanceMi": 57.0, p + "SignalLeveldB": -20.0},
	}
	for name, fn := range filters.BuiltinFilterFunctions {
		f := filters.BuiltinFilter{}
		set(reflect.ValueOf(&f).Elem().FieldByName(name))
		for i, m := range messages {
			detail, panicked := call(fn, f, m)
			if panicked {
				continue
			}
			for _, word := range forbidden {
				if strings.Contains(detail, word) {
					t.Errorf("%s, message %d: the detail %q holds %q", name, i, detail, word)
				}
			}
		}
	}
}

// call runs a condition, which may not cope with a value this test made up.
func call(fn func(filters.BuiltinFilter, core.APMessage) (bool, string, error), f filters.BuiltinFilter, m core.APMessage) (detail string, panicked bool) {
	defer func() {
		if recover() != nil {
			panicked = true
		}
	}()
	// What a condition says when it could not check is not a detail.
	_, detail, err := fn(f, m)
	if err != nil {
		detail = ""
	}
	return detail, false
}

// set gives a field some value that is not zero.
func set(v reflect.Value) {
	switch v.Kind() {
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(3)
	case reflect.Float64:
		v.SetFloat(1)
	case reflect.String:
		v.SetString("x")
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		set(v.Index(0))
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		set(v.Elem())
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				set(v.Field(i))
			}
		}
	}
}

// What a condition turned around is said in words, not in a marker.
func TestNoInvertMarkers(t *testing.T) {
	for name, f := range map[string]filters.BuiltinFilter{
		"invert":        {Invert: true, MinTextLength: 3},
		"invert result": {InvertResult: true, MinTextLength: 3},
		"both":          {Invert: true, InvertResult: true, MinTextLength: 3},
	} {
		for _, text := range []string{"MADE UP", "NO"} {
			_, reason, _ := f.Filter(nil, core.APMessage{p + "MessageText": text})
			if strings.Contains(reason, "_INVERTED_") || strings.Contains(reason, "_RESULT_INVERTED_") {
				t.Errorf("%s, %q: the reason is %q", name, text, reason)
			}
		}
	}
	step := filters.FilterStep{Builtin: filters.BuiltinFilter{Invert: true, MinTextLength: 3}}
	var rows []core.TraceRow
	_, _, _, _ = step.RunTraced(nil, core.APMessage{p + "MessageText": "MADE UP"}, core.Sighting{}, &rows)
	if len(rows) != 1 || !rows[0].Inverted || rows[0].Result != core.ResultFiltered {
		t.Errorf("rows %+v", rows)
	}
}
