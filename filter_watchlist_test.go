package main

import "testing"

func TestWatchlistFilters(t *testing.T) {
	yes, no := true, false
	const p = "WatchlistAnnotator."
	hit := APMessage{p + "Hit": true, p + "Category": "Other Air Forces", p + "CMPG": "Mil", p + "Tag2": "Tag Two"}
	miss := APMessage{p + "Hit": false}
	in := func(c ...string) BuiltinFilter { return BuiltinFilter{WatchlistCategories: c} }
	checkFilters(t, map[string]filterCase{
		"listed":            {BuiltinFilter{WatchlistHit: &yes}, hit, false},
		"not listed":        {BuiltinFilter{WatchlistHit: &yes}, miss, true},
		"only unlisted":     {BuiltinFilter{WatchlistHit: &no}, hit, true},
		"no list":           {BuiltinFilter{WatchlistHit: &yes}, APMessage{}, false},
		"no list, strict":   {BuiltinFilter{WatchlistHit: &yes, FilterOnFailure: true}, APMessage{}, true},
		"category":          {in("other air forces"), hit, false},
		"CMPG":              {in("mil"), hit, false},
		"tag":               {in("Police Forces", "tag two"), hit, false},
		"other category":    {in("Police Forces"), hit, true},
		"category, a miss":  {in("Mil"), miss, true},
		"category, no list": {in("Mil"), APMessage{}, false},
	})
	if len(checkFilter(BuiltinFilter{WatchlistCategories: []string{}})) == 0 || len(checkFilter(in(" "))) == 0 {
		t.Error("an empty list was accepted")
	}
}
