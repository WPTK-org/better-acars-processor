package filters_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestWatchlistFilters(t *testing.T) {
	yes, no := true, false
	const p = "WatchlistAnnotator."
	hit := core.APMessage{p + "Hit": true, p + "Category": "Other Air Forces", p + "CMPG": "Mil", p + "Tag2": "Tag Two"}
	miss := core.APMessage{p + "Hit": false}
	in := func(c ...string) filters.BuiltinFilter { return filters.BuiltinFilter{WatchlistCategories: c} }
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"listed":            {Filter: filters.BuiltinFilter{WatchlistHit: &yes}, M: hit, Want: false},
		"not listed":        {Filter: filters.BuiltinFilter{WatchlistHit: &yes}, M: miss, Want: true},
		"only unlisted":     {Filter: filters.BuiltinFilter{WatchlistHit: &no}, M: hit, Want: true},
		"no list":           {Filter: filters.BuiltinFilter{WatchlistHit: &yes}, M: core.APMessage{}, Want: false},
		"no list, strict":   {Filter: filters.BuiltinFilter{WatchlistHit: &yes, FilterOnFailure: true}, M: core.APMessage{}, Want: true},
		"category":          {Filter: in("other air forces"), M: hit, Want: false},
		"CMPG":              {Filter: in("mil"), M: hit, Want: false},
		"tag":               {Filter: in("Police Forces", "tag two"), M: hit, Want: false},
		"other category":    {Filter: in("Police Forces"), M: hit, Want: true},
		"category, a miss":  {Filter: in("Mil"), M: miss, Want: true},
		"category, no list": {Filter: in("Mil"), M: core.APMessage{}, Want: false},
	})
	if len(filters.CheckFilter(filters.BuiltinFilter{WatchlistCategories: []string{}})) == 0 || len(filters.CheckFilter(in(" "))) == 0 {
		t.Error("an empty list was accepted")
	}
}
