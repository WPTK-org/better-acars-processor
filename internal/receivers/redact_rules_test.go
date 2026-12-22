package receivers_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
)

// What cannot work after redaction is refused when the config is loaded.
func TestIdentifierFiltersAfterRedactionAreRefused(t *testing.T) {
	redact := config.ProcessingStep{Redact: receivers.RedactStep{Enabled: true}}
	hashed := config.ProcessingStep{Redact: receivers.RedactStep{Enabled: true, Identifiers: "hash", Salt: "made-up-salt-16-characters"}}
	lists := func(f filters.BuiltinFilter) config.ProcessingStep {
		return config.ProcessingStep{Filter: filters.FilterStep{Builtin: f}}
	}
	cooldown := func(by string) config.ProcessingStep {
		return config.ProcessingStep{Filter: filters.FilterStep{Cooldown: filters.CooldownFilter{Seconds: 1, By: by}}}
	}
	excluded := lists(filters.BuiltinFilter{ExcludeTailCodes: []string{"N1"}})
	sameStep := excluded
	sameStep.Redact = redact.Redact
	for name, c := range map[string]struct {
		steps []config.ProcessingStep
		ok    bool
	}{
		"exclude tails":          {[]config.ProcessingStep{redact, excluded}, false},
		"exclude flights":        {[]config.ProcessingStep{redact, lists(filters.BuiltinFilter{ExcludeFlightNumbers: []string{"XY1"}})}, false},
		"exclude prefixes":       {[]config.ProcessingStep{redact, lists(filters.BuiltinFilter{ExcludeFlightPrefixes: []string{"XY"}})}, false},
		"exclude stations":       {[]config.ProcessingStep{redact, lists(filters.BuiltinFilter{ExcludeStationIDs: []string{"A"}})}, false},
		"exclude in Unless":      {[]config.ProcessingStep{redact, {Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{Labels: []string{"H1"}}, Unless: &excluded.Filter.Builtin}}}, false},
		"hashed, exclude tails":  {[]config.ProcessingStep{hashed, excluded}, false},
		"cooldown by tail":       {[]config.ProcessingStep{redact, cooldown("")}, false},
		"cooldown by flight":     {[]config.ProcessingStep{redact, cooldown("flight")}, false},
		"cooldown by station":    {[]config.ProcessingStep{redact, cooldown("station")}, false},
		"hashed, by tail":        {[]config.ProcessingStep{hashed, cooldown("tail")}, true},
		"hashed, by station":     {[]config.ProcessingStep{hashed, cooldown("station")}, false},
		"the redacting step":     {[]config.ProcessingStep{sameStep}, true},
		"before redaction":       {[]config.ProcessingStep{excluded, redact}, true},
		"other filters after it": {[]config.ProcessingStep{redact, lists(filters.BuiltinFilter{ExcludeLabels: []string{"H1"}})}, true},
	} {
		err := config.CheckOptions(config.Config{Steps: c.steps})
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
