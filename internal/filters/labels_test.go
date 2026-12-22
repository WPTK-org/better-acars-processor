package main

import "testing"

func TestLabelGroups(t *testing.T) {
	msg := func(label string) APMessage { return APMessage{ACARSProcessorPrefix + "Label": label} }
	checkFilters(t, map[string]filterCase{
		"in the group":     {BuiltinFilter{Labels: []string{"group:oooi"}}, msg("QB"), false},
		"not in the group": {BuiltinFilter{Labels: []string{"group:oooi"}}, msg("H1"), true},
		"group and label":  {BuiltinFilter{Labels: []string{"group:oooi", "H1"}}, msg("H1"), false},
		"excluded":         {BuiltinFilter{ExcludeLabels: []string{"group:link"}}, msg("_\x7f"), true},
		"skipped": {BuiltinFilter{WordAlerts: []WordAlert{{Words: []string{"a"}, SkipLabels: []string{"group:link"}}}},
			APMessage{ACARSProcessorPrefix + "Label": "Q0", ACARSProcessorPrefix + "MessageText": "a"}, true},
	})
	for name, f := range map[string]BuiltinFilter{
		"Labels": {Labels: []string{"group:nothing"}}, "ExcludeLabels": {ExcludeLabels: []string{"group:"}},
		"SkipLabels": {WordAlerts: []WordAlert{{Words: []string{"a"}, SkipLabels: []string{"group:x"}}}},
	} {
		if len(checkFilter(f)) == 0 {
			t.Errorf("%s: an unknown group was accepted", name)
		}
	}
}

func TestLabelAnnotator(t *testing.T) {
	a := LabelAnnotator{Enabled: true, Descriptions: map[string]string{"H1": "mine", "ZZ": "made up"}}
	for label, want := range map[string]any{"Q0": "Link test", "H1": "mine", "ZZ": "made up", "_\x7f": labelDescriptions["_d"], "??": nil} {
		added, err := a.Annotate(newStore(), APMessage{ACARSProcessorPrefix + "Label": label})
		if err != nil || added[ACARSProcessorPrefix+"LabelDescription"] != want || added["LabelAnnotator.LabelDescription"] != want {
			t.Errorf("%q: %v %v", label, added, err)
		}
	}
}
