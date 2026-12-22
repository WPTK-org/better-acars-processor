package main

import (
	"slices"
	"strings"
)

// The key under which the pipeline gives annotators the place to note what
// they found about the aircraft. It is there only while they run.
const seenKey = "\x00identities"

// selectAnnotated selects among the fields an annotator added to m, after
// noting what they say names the aircraft: redaction has to know that even if
// it is not selected.
func selectAnnotated(m, added APMessage, selected []string) {
	if seen, ok := m[seenKey].(*[]identity); ok {
		*seen = append(*seen, identities(added)...)
	}
	selectFields(added, selected)
}

// identities is what the fields of m, the annotators' included, say names this
// aircraft and flight.
func identities(m APMessage) (found []identity) {
	for key, value := range m {
		s, _ := value.(string)
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		named := func(names ...string) bool {
			return slices.ContainsFunc(names, func(name string) bool { return hasFieldName(key, name) })
		}
		switch {
		case named("TailCode", "AircraftTailCode", "Registration"):
			found = append(found, identity{tail: s})
		case named("FlightNumber", "FlightNumberICAO", "FlightNumberIATA", "Callsign", "CallsignICAO", "CallsignIATA"):
			found = append(found, identity{flight: s})
		case named("ICAO", "AircraftHexCode", "HexCode", "ModeS"):
			found = append(found, identity{icao: s})
		}
	}
	return found
}
