package filters_test

import (
	"errors"
	"runtime"
	"strings"
	"testing"
	"weak"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"github.com/expr-lang/expr/vm"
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

// A comparison with a field the message does not have says nothing about the
// message, so it follows FilterOnFailure, as every option without data does.
func TestExpressionOnMissingField(t *testing.T) {
	m := core.APMessage{core.ACARSProcessorPrefix + "MessageText": "MADE UP"}
	for _, source := range []string{
		`fields["Made.Up"] < 50`, `50 > fields["Made.Up"]`, `not fields["Made.Up"]`,
		`fields["Made.Up"] and Emergency`, `int(fields["Made.Up"]) > 1`, `len(fields["Made.Up"]) > 1`,
	} {
		for _, strict := range []bool{false, true} {
			f := filters.BuiltinFilter{Expression: source, FilterOnFailure: strict}
			if dropped, _, err := f.Filter(nil, m); dropped != strict || err != nil {
				t.Errorf("%s, FilterOnFailure %t: dropped = %t, error %v", source, strict, dropped, err)
			}
		}
	}
	// A real mistake is still one, also beside fields that are there.
	for _, source := range []string{`int(Text) > 1`, `fields["ACARSProcessor.MessageText"] < 50`} {
		if _, _, err := (filters.BuiltinFilter{Expression: source}).Filter(nil, m); err == nil || errors.Is(err, core.ErrNoData) {
			t.Errorf("%s: error %v", source, err)
		}
	}
}

// The log names the filter and the option that could not be checked, also when
// the message goes on.
func TestFilterErrorNamesTheOption(t *testing.T) {
	c := config.Config{Steps: []config.ProcessingStep{{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{Expression: `int(Text) > 1`}}}}}
	testutil.UseConfig(t, c)
	logs := testutil.CaptureLogs(t)
	app.NewPipeline(c.Steps, core.NewStore()).Process(core.APMessageQeueueItem{
		APMessage: core.APMessage{core.ACARSProcessorPrefix + "MessageText": "MADE UP"},
	})
	if want := "in step number 1: BuiltinFilter(Expression): "; !strings.Contains(logs.String(), want) {
		t.Errorf("no %q in the log: %s", want, logs.String())
	}
}

// What is compiled for a config goes with it: a page checks each version of a draft.
func TestCompiledExpressionGoesWithItsConfig(t *testing.T) {
	text := "Steps:\n  - Filter:\n      Builtin: {Expression: 'Label == \"MADE UP 1\"'}\n      Unless: {Expression: 'Label == \"MADE UP 2\"'}\n"
	var programs []weak.Pointer[vm.Program]
	func() {
		loaded, _, err := config.Parse([]byte(text), t.TempDir(), config.Options{Sandbox: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range loaded.Config.Steps[0].Filter.Builtins() {
			if f.Program() == nil {
				t.Fatalf("%s was not compiled with its config", f.Expression)
			}
			programs = append(programs, weak.Make(f.Program()))
		}
	}()
	runtime.GC()
	for i, p := range programs {
		if p.Value() != nil {
			t.Errorf("expression %d is kept after its config is gone", i+1)
		}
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
