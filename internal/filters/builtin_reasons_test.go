package filters_test

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	_ "github.com/WPTK-org/better-acars-processor/v3/internal/annotators" // adds the filters on what it annotates
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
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

// No detail names an option or carries a marker, for any condition, and the
// conditions are really run: the test fails on one that panics or gives an
// error it is not allowed, on one that no message makes filter, and on too few
// that gave a detail.
func TestBuiltinDetailsArePlain(t *testing.T) {
	forbidden := []string{"BuiltinFilter", "_INVERTED_", "INVERTED"}
	for name := range filters.BuiltinFilterFunctions {
		forbidden = append(forbidden, name)
	}
	messages := []core.APMessage{
		{},
		{p + "MessageText": "cat zzzqx bird", p + "Label": "H1", p + "Kind": "ACARS", p + "TailCode": "N00001", p + "From": "Aircraft"},
		{p + "MessageText": "COFFEE AND LAV", p + "FlightNumber": "XX0001", p + "StationId": "ST1", p + "AircraftDistanceNm": 50.0, p + "AircraftDistanceMi": 57.0, p + "SignalLeveldB": -20.0},
		// What only a decoded message or an annotator brings.
		{
			p + "MessageText": "made up text", p + "UnixTimestamp": int64(1), p + "LLMProcessedNumber": int64(5), p + "FrequencyMHz": 131.55,
			"ACARSMessage.ASSStatus": "x", "ACARSMessage.More": true, "ACARSMessage.ErrorCode": 9.0,
			"ADSBAnnotator.Squawk": "1200", "ADSBAnnotator.Emergency": "none", "ADSBAnnotator.Military": false, "ADSBAnnotator.Interesting": false,
			"WatchlistAnnotator.Hit": false, "WatchlistAnnotator.Category": "Zzz",
		},
	}
	// Each of these makes the conditions that drop on the opposite filter.
	messages = append(messages, core.APMessage{
		p + "MessageText": "\ufffd\ufffd made up", p + "Label": "x", p + "FlightNumber": "X", p + "StationId": "X", p + "TailCode": "X",
		p + "From": "Ground station", p + "AircraftDistanceNm": 1.0, p + "AircraftDistanceMi": 1.0, p + "SignalLeveldB": 5.0,
		p + "LLMProcessedNumber": int64(1), "ACARSMessage.ASSStatus": "y", "ACARSMessage.More": false,
	})
	// PreviousMessageSimilarity reads the saved messages.
	testutil.NewTestDB(t)
	testutil.CompiledPattern(t, "x")
	var gives, never []string
	for name, fn := range filters.BuiltinFilterFunctions {
		f := filters.BuiltinFilter{}
		set(reflect.ValueOf(&f).Elem().FieldByName(name))
		if value, ok := setTo[name]; ok {
			reflect.ValueOf(&f).Elem().FieldByName(name).Set(reflect.ValueOf(value))
		}
		var gave, checked bool
		for i, m := range messages {
			filtered, detail, err := call(t, name, fn, f, m)
			if err != nil {
				// A message without what the condition reads is not one it can check.
				if !expectedError(name, err) {
					t.Errorf("%s, message %d: unexpected error: %v", name, i, err)
				}
				continue
			}
			// A condition is reached when a message makes it filter: only then
			// does its detail have its say.
			if filtered {
				checked = true
				if detail != "" {
					gave = true
				}
			}
			for _, word := range forbidden {
				if strings.Contains(detail, word) {
					t.Errorf("%s, message %d: the detail %q holds %q", name, i, detail, word)
				}
			}
		}
		if !checked {
			never = append(never, name)
		}
		if gave {
			gives = append(gives, name)
		}
	}
	// Which conditions give a phrase, and which this test cannot reach with its
	// messages, are named. A condition that starts always to fail or to give
	// nothing, or one that gains a phrase, changes these lists and fails here.
	slices.Sort(gives)
	slices.Sort(never)
	conditions := builtinConditions()
	if len(conditions) != len(filters.BuiltinFilterFunctions) {
		t.Errorf("%d conditions are set in a BuiltinFilter, %d have a function", len(conditions), len(filters.BuiltinFilterFunctions))
	}
	reached := len(filters.BuiltinFilterFunctions) - len(never)
	t.Logf("%d of %d conditions reached (some message made them filter), %d named in unreachable", reached, len(conditions), len(unreachable))
	if want := len(conditions) - len(unreachable); reached != want {
		t.Errorf("%d conditions reached (filtered a message), want %d: %v never filtered one", reached, want, never)
	}
	if want := []string{"DictionaryPhraseLengthMinimum", "Fields"}; !slices.Equal(gives, want) {
		t.Errorf("conditions with a detail: %v", gives)
	}
	if want := slices.Sorted(maps.Keys(unreachable)); !slices.Equal(never, want) {
		t.Errorf("conditions this test could not run: %v, want %v", never, want)
	}
}

// allowedErrors is what each condition may say, on a message without what it
// reads or on what the test did not set up. A condition not listed may not fail.
var allowedErrors = map[string][]string{
	"ASSStatus":                 {noData},
	"AboveDistanceMi":           {noData},
	"AboveDistanceNm":           {noData},
	"AboveSignaldB":             {noData},
	"BelowDistanceMi":           {noData},
	"BelowDistanceNm":           {noData},
	"BelowSignaldB":             {noData},
	"EmergencyStatus":           {noData},
	"Emergency":                 {noData},
	"Frequency":                 {noData},
	"FromAircraft":              {noData},
	"FromGroundStation":         {noData},
	"Interesting":               {noData},
	"Kinds":                     {noData},
	"LLMProcessedNumberAbove":   {noData},
	"LLMProcessedNumberBelow":   {noData},
	"MaxAgeSeconds":             {noData},
	"MaximumDecodeErrors":       {noData},
	"Military":                  {noData},
	"More":                      {noData},
	"PreviousMessageSimilarity": {noData},
	"Squawks":                   {noData},
	"WatchlistCategories":       {noData},
	"WatchlistHit":              {noData},
	"DuplicateWindowSeconds":    {noData, "was not set up"},
	"Expression":                {"unknown name"},
}

// expectedError tells whether the condition may give err.
func expectedError(name string, err error) bool {
	for _, text := range allowedErrors[name] {
		if text == noData && errors.Is(err, core.ErrNoData) || text != noData && strings.Contains(err.Error(), text) {
			return true
		}
	}
	return false
}

// noData stands in allowedErrors for core.ErrNoData.
const noData = "<no data>"

// call runs a condition. A panic fails the test; an error is returned.
func call(t *testing.T, name string, fn func(filters.BuiltinFilter, core.APMessage) (bool, string, error), f filters.BuiltinFilter, m core.APMessage) (filtered bool, detail string, err error) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s panicked: %v", name, r)
			err = fmt.Errorf("panic")
		}
	}()
	filtered, detail, err = fn(f, m)
	return filtered, detail, err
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

// A condition turned around by InvertResult is marked so in the row and the
// reason, and has no option, which is what filtered nothing by itself.
func TestInvertResultRow(t *testing.T) {
	step := filters.FilterStep{Builtin: filters.BuiltinFilter{InvertResult: true, MinTextLength: 3}}
	var rows []core.TraceRow
	name, filtered, _, _ := step.RunTraced(nil, core.APMessage{p + "MessageText": "MADE UP"}, core.Sighting{}, &rows)
	if !filtered || len(rows) != 1 {
		t.Fatalf("filtered %v, rows %+v", filtered, rows)
	}
	row := rows[0]
	if !row.Inverted || row.Option != "" || row.Result != core.ResultFiltered {
		t.Errorf("row %+v", row)
	}
	if !strings.Contains(name, "(result inverted)") || strings.Contains(name, "INVERTED") {
		t.Errorf("name %q", name)
	}
	_, reason, _ := step.Builtin.Filter(nil, core.APMessage{p + "MessageText": "MADE UP"})
	if reason != "result inverted" {
		t.Errorf("reason %q", reason)
	}
}

// setTo is the value of a condition where the one that set gives would never
// make it filter.
var setTo = map[string]any{"MaximumGarbledShare": 0.1, "AboveDistanceNm": 100.0, "AboveDistanceMi": 100.0}

// unreachable are the conditions this test cannot run, and why.
var unreachable = map[string]string{
	"DuplicateWindowSeconds":    "it remembers messages in memory that only a loaded filter sets up",
	"Expression":                "its program is compiled when the config is loaded",
	"PreviousMessageSimilarity": "it compares with saved messages, and the test saves none",
}

// builtinConditions are the names of the checks of a BuiltinFilter that are not
// deprecated: its exported fields except the settings and the old names that
// are kept out of the config.
func builtinConditions() (names []string) {
	typ := reflect.TypeFor[filters.BuiltinFilter]()
	for i := range typ.NumField() {
		field := typ.Field(i)
		switch {
		case !field.IsExported(), field.Tag.Get("yaml") == "-":
		case slices.Contains([]string{"FilterOnFailure", "Invert", "InvertResult"}, field.Name):
		default:
			names = append(names, field.Name)
		}
	}
	return names
}
