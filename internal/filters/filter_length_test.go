package filters_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestTextLength(t *testing.T) {
	text := func(s string) core.APMessage { return core.APMessage{core.ACARSProcessorPrefix + "MessageText": s} }
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"long enough":               {Filter: filters.BuiltinFilter{MinTextLength: 3}, M: text("ABC"), Want: false},
		"too short":                 {Filter: filters.BuiltinFilter{MinTextLength: 3}, M: text("AB"), Want: true},
		"space around not counted":  {Filter: filters.BuiltinFilter{MinTextLength: 3}, M: text("  AB \n"), Want: true},
		"characters, not bytes":     {Filter: filters.BuiltinFilter{MaxTextLength: 2}, M: text("éé"), Want: false},
		"too long":                  {Filter: filters.BuiltinFilter{MaxTextLength: 2}, M: text("ABC"), Want: true},
		"no text is length 0":       {Filter: filters.BuiltinFilter{MinTextLength: 1}, M: core.APMessage{}, Want: true},
		"no text is under the most": {Filter: filters.BuiltinFilter{MaxTextLength: 1}, M: core.APMessage{}, Want: false},
	})
	for name, f := range map[string]filters.BuiltinFilter{"negative": {MinTextLength: -1}, "none can pass": {MinTextLength: 5, MaxTextLength: 4}} {
		if len(filters.CheckFilter(f)) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}
