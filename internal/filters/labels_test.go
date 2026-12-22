package filters_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestLabelGroups(t *testing.T) {
	msg := func(label string) core.APMessage { return core.APMessage{core.ACARSProcessorPrefix + "Label": label} }
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"in the group":     {Filter: filters.BuiltinFilter{Labels: []string{"group:oooi"}}, M: msg("QB"), Want: false},
		"not in the group": {Filter: filters.BuiltinFilter{Labels: []string{"group:oooi"}}, M: msg("H1"), Want: true},
		"group and label":  {Filter: filters.BuiltinFilter{Labels: []string{"group:oooi", "H1"}}, M: msg("H1"), Want: false},
		"excluded":         {Filter: filters.BuiltinFilter{ExcludeLabels: []string{"group:link"}}, M: msg("_\x7f"), Want: true},
		"skipped": {Filter: filters.BuiltinFilter{WordAlerts: []filters.WordAlert{{Words: []string{"a"}, SkipLabels: []string{"group:link"}}}},
			M: core.APMessage{core.ACARSProcessorPrefix + "Label": "Q0", core.ACARSProcessorPrefix + "MessageText": "a"}, Want: true},
	})
	for name, f := range map[string]filters.BuiltinFilter{
		"Labels": {Labels: []string{"group:nothing"}}, "ExcludeLabels": {ExcludeLabels: []string{"group:"}},
		"SkipLabels": {WordAlerts: []filters.WordAlert{{Words: []string{"a"}, SkipLabels: []string{"group:x"}}}},
	} {
		if len(filters.CheckFilter(f)) == 0 {
			t.Errorf("%s: an unknown group was accepted", name)
		}
	}
}
