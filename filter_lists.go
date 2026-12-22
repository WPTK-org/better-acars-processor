package main

import (
	"slices"
	"strings"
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
		"TailCodes":             {"TailCode", func(f BuiltinFilter) []string { return f.TailCodes }, NormalizeAircraftRegistration, false, false},
		"ExcludeTailCodes":      {"TailCode", func(f BuiltinFilter) []string { return f.ExcludeTailCodes }, NormalizeAircraftRegistration, false, true},
		"FlightNumbers":         {"FlightNumber", func(f BuiltinFilter) []string { return f.FlightNumbers }, upperTrimmed, false, false},
		"ExcludeFlightNumbers":  {"FlightNumber", func(f BuiltinFilter) []string { return f.ExcludeFlightNumbers }, upperTrimmed, false, true},
		"FlightPrefixes":        {"FlightNumber", func(f BuiltinFilter) []string { return f.FlightPrefixes }, upperTrimmed, true, false},
		"ExcludeFlightPrefixes": {"FlightNumber", func(f BuiltinFilter) []string { return f.ExcludeFlightPrefixes }, upperTrimmed, true, true},
		"StationIDs":            {"StationId", func(f BuiltinFilter) []string { return f.StationIDs }, upperTrimmed, false, false},
		"ExcludeStationIDs":     {"StationId", func(f BuiltinFilter) []string { return f.ExcludeStationIDs }, upperTrimmed, false, true},
	} {
		BuiltinFilterFunctions[name] = func(f BuiltinFilter, m APMessage) (bool, string, error) {
			value := l.form(GetAPMessageCommonFieldAsString(m, l.field))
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
	BuiltinFilterFunctions["ExcludeLabels"] = func(f BuiltinFilter, m APMessage) (bool, string, error) {
		return hasLabel(f.ExcludeLabels, GetAPMessageCommonFieldAsString(m, "Label")), "", nil
	}
}

func upperTrimmed(s string) string {
	return strings.ToUpper(strings.TrimSpace(s))
}

// listOptions is every list option of a filter with its name, to check them.
func (f BuiltinFilter) listOptions() map[string][]string {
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
