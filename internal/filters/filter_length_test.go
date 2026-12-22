package main

import "testing"

func TestTextLength(t *testing.T) {
	text := func(s string) APMessage { return APMessage{ACARSProcessorPrefix + "MessageText": s} }
	checkFilters(t, map[string]filterCase{
		"long enough":               {BuiltinFilter{MinTextLength: 3}, text("ABC"), false},
		"too short":                 {BuiltinFilter{MinTextLength: 3}, text("AB"), true},
		"space around not counted":  {BuiltinFilter{MinTextLength: 3}, text("  AB \n"), true},
		"characters, not bytes":     {BuiltinFilter{MaxTextLength: 2}, text("éé"), false},
		"too long":                  {BuiltinFilter{MaxTextLength: 2}, text("ABC"), true},
		"no text is length 0":       {BuiltinFilter{MinTextLength: 1}, APMessage{}, true},
		"no text is under the most": {BuiltinFilter{MaxTextLength: 1}, APMessage{}, false},
	})
	for name, f := range map[string]BuiltinFilter{"negative": {MinTextLength: -1}, "none can pass": {MinTextLength: 5, MaxTextLength: 4}} {
		if len(checkFilter(f)) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}
