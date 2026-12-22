package main

import "testing"

func TestInvertResult(t *testing.T) {
	p := ACARSProcessorPrefix
	f := BuiltinFilter{Labels: []string{"H1"}, TailCode: "N1", InvertResult: true}
	strict := f
	strict.FilterOnFailure = true
	level := BuiltinFilter{Labels: []string{"H1"}, AboveDistanceNm: 5, InvertResult: true}
	checkFilters(t, map[string]filterCase{
		"both hold, so filtered":     {f, APMessage{p + "Label": "H1", p + "TailCode": "N1"}, true},
		"one fails, so kept":         {f, APMessage{p + "Label": "H1", p + "TailCode": "N2"}, false},
		"both fail":                  {f, APMessage{}, false},
		"cannot tell":                {level, APMessage{p + "Label": "H1"}, false},
		"cannot tell, strict":        {BuiltinFilter{Labels: []string{"H1"}, AboveDistanceNm: 5, InvertResult: true, FilterOnFailure: true}, APMessage{p + "Label": "H1"}, true},
		"one already fails, strict":  {BuiltinFilter{Labels: []string{"SA"}, AboveDistanceNm: 5, InvertResult: true, FilterOnFailure: true}, APMessage{p + "Label": "H1"}, false},
		"Invert still is per option": {BuiltinFilter{Labels: []string{"H1"}, TailCode: "N1", Invert: true}, APMessage{p + "Label": "H1", p + "TailCode": "N2"}, true},
	})
}

func TestUnless(t *testing.T) {
	p := ACARSProcessorPrefix
	yes := true
	f := FilterStep{Builtin: BuiltinFilter{Labels: []string{"H1"}}, Unless: &BuiltinFilter{Emergency: &yes}}
	for name, c := range map[string]struct {
		m    APMessage
		want bool
	}{
		"passes anyway":     {APMessage{p + "Label": "H1"}, false},
		"rescued":           {APMessage{p + "Label": "SA", "Tar1090Annotator.Squawk": "7700"}, false},
		"not rescued":       {APMessage{p + "Label": "SA", "Tar1090Annotator.Squawk": "1200"}, true},
		"Unless cannot say": {APMessage{p + "Label": "SA"}, true},
	} {
		if _, got, _ := f.Filter(nil, c.m); got != c.want {
			t.Errorf("%s: filtered %t", name, got)
		}
	}
}

func TestSkipRemainingFilters(t *testing.T) {
	p := ACARSProcessorPrefix
	useConfig(t, Config{})
	steps := []ProcessingStep{
		{Filter: FilterStep{Builtin: BuiltinFilter{AboveDistanceNm: 5}, SkipRemainingFilters: true}},
		{Filter: FilterStep{Builtin: BuiltinFilter{Labels: []string{"H1"}}, SelectedFields: []string{p + "Label", p + "AircraftDistanceNm"}}},
	}
	for name, c := range map[string]struct {
		m    APMessage
		want uint64
	}{
		"skipped":                       {APMessage{p + "Label": "SA", p + "AircraftDistanceNm": 9.0, "Made": "x"}, 1},
		"kept for want of data, not so": {APMessage{p + "Label": "SA", "Made": "x"}, 0},
	} {
		before := finished.Load()
		newPipeline(steps, newStore()).process(APMessageQeueueItem{APMessage: c.m})
		if got := finished.Load() - before; got != c.want {
			t.Errorf("%s: finished %d", name, got)
		}
		// Skipping the filter does not skip choosing fields.
		if _, ok := c.m["Made"]; ok && c.want == 1 {
			t.Errorf("%s: SelectedFields was not applied", name)
		}
	}
}

func TestCompositionSettingsAreChecked(t *testing.T) {
	step := func(f FilterStep) Config { return Config{Steps: []ProcessingStep{{Filter: f}}} }
	for name, f := range map[string]FilterStep{
		"empty Unless":        {Builtin: BuiltinFilter{Labels: []string{"H1"}}, Unless: &BuiltinFilter{}},
		"Unless alone":        {Unless: &BuiltinFilter{Labels: []string{"H1"}}},
		"repeats in Unless":   {Builtin: BuiltinFilter{Labels: []string{"H1"}}, Unless: &BuiltinFilter{DuplicateWindowSeconds: 1}},
		"strict Unless":       {Builtin: BuiltinFilter{Labels: []string{"H1"}}, Unless: &BuiltinFilter{Labels: []string{"H1"}, FilterOnFailure: true}},
		"bad Unless":          {Builtin: BuiltinFilter{Labels: []string{"H1"}}, Unless: &BuiltinFilter{Labels: []string{}}},
		"skip with no filter": {SkipRemainingFilters: true},
	} {
		if checkOptions(step(f)) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
