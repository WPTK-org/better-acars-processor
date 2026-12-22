package filters

import (
	"slices"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// The list options. A keep list drops a message whose value is not in it, one
// without the value included; an exclude list drops a message whose value is in
// it. Case does not matter, nor do spaces around a value.
func init() {
	for name, l := range map[string]struct {
		field string
		list  func(BuiltinFilter) []string
		// form is how both the value and the terms are compared.
		form            func(string) string
		prefix, exclude bool
	}{
		"TailCodes":             {"TailCode", func(f BuiltinFilter) []string { return f.TailCodes }, core.NormalizeAircraftRegistration, false, false},
		"ExcludeTailCodes":      {"TailCode", func(f BuiltinFilter) []string { return f.ExcludeTailCodes }, core.NormalizeAircraftRegistration, false, true},
		"FlightNumbers":         {"FlightNumber", func(f BuiltinFilter) []string { return f.FlightNumbers }, core.UpperTrimmed, false, false},
		"ExcludeFlightNumbers":  {"FlightNumber", func(f BuiltinFilter) []string { return f.ExcludeFlightNumbers }, core.UpperTrimmed, false, true},
		"FlightPrefixes":        {"FlightNumber", func(f BuiltinFilter) []string { return f.FlightPrefixes }, core.UpperTrimmed, true, false},
		"ExcludeFlightPrefixes": {"FlightNumber", func(f BuiltinFilter) []string { return f.ExcludeFlightPrefixes }, core.UpperTrimmed, true, true},
		"StationIDs":            {"StationId", func(f BuiltinFilter) []string { return f.StationIDs }, core.UpperTrimmed, false, false},
		"ExcludeStationIDs":     {"StationId", func(f BuiltinFilter) []string { return f.ExcludeStationIDs }, core.UpperTrimmed, false, true},
	} {
		BuiltinFilterFunctions[name] = func(f BuiltinFilter, m core.APMessage) (bool, string, error) {
			value := l.form(core.GetAPMessageCommonFieldAsString(m, l.field))
			found := value != "" && slices.ContainsFunc(l.list(f), func(term string) bool {
				term = l.form(term)
				if l.prefix {
					return strings.HasPrefix(value, term)
				}
				return value == term
			})
			return found == l.exclude, "", nil
		}
	}
}

func init() {
	BuiltinFilterFunctions["ExcludeLabels"] = func(f BuiltinFilter, m core.APMessage) (bool, string, error) {
		return core.HasLabel(f.ExcludeLabels, core.GetAPMessageCommonFieldAsString(m, "Label")), "", nil
	}
}

// ListOptions is every list option of a filter with its name, to check them.
func (f BuiltinFilter) ListOptions() map[string][]string {
	return map[string][]string{
		"TailCodes":             f.TailCodes,
		"ExcludeTailCodes":      f.ExcludeTailCodes,
		"FlightNumbers":         f.FlightNumbers,
		"ExcludeFlightNumbers":  f.ExcludeFlightNumbers,
		"FlightPrefixes":        f.FlightPrefixes,
		"ExcludeFlightPrefixes": f.ExcludeFlightPrefixes,
		"StationIDs":            f.StationIDs,
		"ExcludeStationIDs":     f.ExcludeStationIDs,
		"ExcludeLabels":         f.ExcludeLabels,
		"WatchlistCategories":   f.WatchlistCategories,
	}
}
