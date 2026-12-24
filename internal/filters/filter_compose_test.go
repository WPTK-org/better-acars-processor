package filters_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestInvertResult(t *testing.T) {
	p := core.ACARSProcessorPrefix
	f := filters.BuiltinFilter{Labels: []string{"H1"}, TailCode: "N1", InvertResult: true}
	strict := f
	strict.FilterOnFailure = true
	level := filters.BuiltinFilter{Labels: []string{"H1"}, AboveDistanceNm: 5, InvertResult: true}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"both hold, so filtered":     {Filter: f, M: core.APMessage{p + "Label": "H1", p + "TailCode": "N1"}, Want: true},
		"one fails, so kept":         {Filter: f, M: core.APMessage{p + "Label": "H1", p + "TailCode": "N2"}, Want: false},
		"both fail":                  {Filter: f, M: core.APMessage{}, Want: false},
		"cannot tell":                {Filter: level, M: core.APMessage{p + "Label": "H1"}, Want: false},
		"cannot tell, strict":        {Filter: filters.BuiltinFilter{Labels: []string{"H1"}, AboveDistanceNm: 5, InvertResult: true, FilterOnFailure: true}, M: core.APMessage{p + "Label": "H1"}, Want: true},
		"one already fails, strict":  {Filter: filters.BuiltinFilter{Labels: []string{"SA"}, AboveDistanceNm: 5, InvertResult: true, FilterOnFailure: true}, M: core.APMessage{p + "Label": "H1"}, Want: false},
		"Invert still is per option": {Filter: filters.BuiltinFilter{Labels: []string{"H1"}, TailCode: "N1", Invert: true}, M: core.APMessage{p + "Label": "H1", p + "TailCode": "N2"}, Want: true},
	})
}

func TestUnless(t *testing.T) {
	p := core.ACARSProcessorPrefix
	yes := true
	f := filters.FilterStep{Builtin: filters.BuiltinFilter{Labels: []string{"H1"}}, Unless: &filters.BuiltinFilter{Emergency: &yes}}
	for name, c := range map[string]struct {
		m    core.APMessage
		want bool
	}{
		"passes anyway":     {core.APMessage{p + "Label": "H1"}, false},
		"rescued":           {core.APMessage{p + "Label": "SA", "Tar1090Annotator.Squawk": "7700"}, false},
		"not rescued":       {core.APMessage{p + "Label": "SA", "Tar1090Annotator.Squawk": "1200"}, true},
		"Unless cannot say": {core.APMessage{p + "Label": "SA"}, true},
	} {
		if _, got, _ := f.Filter(nil, c.m); got != c.want {
			t.Errorf("%s: filtered %t", name, got)
		}
	}
}

// Unless with InvertResult keeps what does not match all of it, and still
// nothing it cannot tell.
func TestUnlessInvertResult(t *testing.T) {
	p := core.ACARSProcessorPrefix
	f := filters.FilterStep{
		Builtin: filters.BuiltinFilter{Labels: []string{"H1"}},
		Unless:  &filters.BuiltinFilter{TailCode: "N1", AboveDistanceNm: 5, InvertResult: true},
	}
	for name, c := range map[string]struct {
		m    core.APMessage
		want bool
	}{
		"both match":                {core.APMessage{p + "TailCode": "N1", p + "AircraftDistanceNm": 9.0}, true},
		"one does not":              {core.APMessage{p + "TailCode": "N2", p + "AircraftDistanceNm": 9.0}, false},
		"one does not, one unknown": {core.APMessage{p + "TailCode": "N2"}, false},
		"one matches, one unknown":  {core.APMessage{p + "TailCode": "N1"}, true},
	} {
		c.m[p+"Label"] = "SA"
		if _, got, _ := f.Filter(nil, c.m); got != c.want {
			t.Errorf("%s: filtered %t", name, got)
		}
	}
}

func TestSkipRemainingFilters(t *testing.T) {
	p := core.ACARSProcessorPrefix
	testutil.UseConfig(t, config.Config{})
	steps := []config.ProcessingStep{
		{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{AboveDistanceNm: 5}, SkipRemainingFilters: true}},
		{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{Labels: []string{"H1"}}, SelectedFields: []string{p + "Label", p + "AircraftDistanceNm"}}},
	}
	for name, c := range map[string]struct {
		m    core.APMessage
		want uint64
	}{
		"skipped":                       {core.APMessage{p + "Label": "SA", p + "AircraftDistanceNm": 9.0, "Made": "x"}, 1},
		"kept for want of data, not so": {core.APMessage{p + "Label": "SA", "Made": "x"}, 0},
	} {
		before := app.Finished.Load()
		app.NewPipeline(steps, core.NewStore()).Process(core.APMessageQeueueItem{APMessage: c.m})
		if got := app.Finished.Load() - before; got != c.want {
			t.Errorf("%s: finished %d", name, got)
		}
		// Skipping the filter does not skip choosing fields.
		if _, ok := c.m["Made"]; ok && c.want == 1 {
			t.Errorf("%s: SelectedFields was not applied", name)
		}
	}
}

func TestCompositionSettingsAreChecked(t *testing.T) {
	step := func(f filters.FilterStep) config.Config {
		return config.Config{Steps: []config.ProcessingStep{{Filter: f}}}
	}
	for name, f := range map[string]filters.FilterStep{
		"empty Unless":        {Builtin: filters.BuiltinFilter{Labels: []string{"H1"}}, Unless: &filters.BuiltinFilter{}},
		"Unless alone":        {Unless: &filters.BuiltinFilter{Labels: []string{"H1"}}},
		"repeats in Unless":   {Builtin: filters.BuiltinFilter{Labels: []string{"H1"}}, Unless: &filters.BuiltinFilter{DuplicateWindowSeconds: 1}},
		"strict Unless":       {Builtin: filters.BuiltinFilter{Labels: []string{"H1"}}, Unless: &filters.BuiltinFilter{Labels: []string{"H1"}, FilterOnFailure: true}},
		"bad Unless":          {Builtin: filters.BuiltinFilter{Labels: []string{"H1"}}, Unless: &filters.BuiltinFilter{Labels: []string{}}},
		"skip with no filter": {SkipRemainingFilters: true},
	} {
		if config.CheckOptions(step(f)) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
