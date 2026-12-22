package main

import (
	"testing"
)

// What cannot work after redaction is refused when the config is loaded.
func TestIdentifierFiltersAfterRedactionAreRefused(t *testing.T) {
	redact := ProcessingStep{Redact: RedactStep{Enabled: true}}
	hashed := ProcessingStep{Redact: RedactStep{Enabled: true, Identifiers: "hash", Salt: "made-up-salt-16-characters"}}
	lists := func(f BuiltinFilter) ProcessingStep { return ProcessingStep{Filter: FilterStep{Builtin: f}} }
	cooldown := func(by string) ProcessingStep {
		return ProcessingStep{Filter: FilterStep{Cooldown: CooldownFilter{Seconds: 1, By: by}}}
	}
	excluded := lists(BuiltinFilter{ExcludeTailCodes: []string{"N1"}})
	sameStep := excluded
	sameStep.Redact = redact.Redact
	for name, c := range map[string]struct {
		steps []ProcessingStep
		ok    bool
	}{
		"exclude tails":          {[]ProcessingStep{redact, excluded}, false},
		"exclude flights":        {[]ProcessingStep{redact, lists(BuiltinFilter{ExcludeFlightNumbers: []string{"XY1"}})}, false},
		"exclude prefixes":       {[]ProcessingStep{redact, lists(BuiltinFilter{ExcludeFlightPrefixes: []string{"XY"}})}, false},
		"exclude stations":       {[]ProcessingStep{redact, lists(BuiltinFilter{ExcludeStationIDs: []string{"A"}})}, false},
		"exclude in Unless":      {[]ProcessingStep{redact, {Filter: FilterStep{Builtin: BuiltinFilter{Labels: []string{"H1"}}, Unless: &excluded.Filter.Builtin}}}, false},
		"hashed, exclude tails":  {[]ProcessingStep{hashed, excluded}, false},
		"cooldown by tail":       {[]ProcessingStep{redact, cooldown("")}, false},
		"cooldown by flight":     {[]ProcessingStep{redact, cooldown("flight")}, false},
		"cooldown by station":    {[]ProcessingStep{redact, cooldown("station")}, false},
		"hashed, by tail":        {[]ProcessingStep{hashed, cooldown("tail")}, true},
		"hashed, by station":     {[]ProcessingStep{hashed, cooldown("station")}, false},
		"the redacting step":     {[]ProcessingStep{sameStep}, true},
		"before redaction":       {[]ProcessingStep{excluded, redact}, true},
		"other filters after it": {[]ProcessingStep{redact, lists(BuiltinFilter{ExcludeLabels: []string{"H1"}})}, true},
	} {
		err := checkOptions(Config{Steps: c.steps})
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
