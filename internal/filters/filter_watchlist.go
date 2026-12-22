package filters

import (
	"slices"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// Filters on what the Watchlist annotator added. Without a list it adds
// nothing, so they cannot be checked.
func init() {
	BuiltinFilterFunctions["WatchlistHit"] = func(f BuiltinFilter, m core.APMessage) (bool, string, error) {
		return core.Flagged(m, "Hit", *f.WatchlistHit)
	}
	BuiltinFilterFunctions["WatchlistCategories"] = func(f BuiltinFilter, m core.APMessage) (bool, string, error) {
		const prefix = "WatchlistAnnotator."
		if _, known := m[prefix+"Hit"].(bool); !known {
			return false, "Watchlist fields were empty", core.ErrNoData
		}
		for _, field := range []string{"Category", "CMPG", "Tag1", "Tag2", "Tag3"} {
			value, _ := m[prefix+field].(string)
			if value != "" && slices.ContainsFunc(f.WatchlistCategories, func(c string) bool { return strings.EqualFold(c, value) }) {
				return false, "", nil
			}
		}
		return true, "", nil
	}
}
