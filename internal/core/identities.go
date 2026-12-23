package core

import (
	"slices"
	"strings"
)

// The key under which the pipeline gives annotators the place to note what
// they found about the aircraft. It is there only while they run.
const SeenKey = "\x00identities"

// NoteIdentities notes what an annotator saw that names the aircraft, flight,
// owner or operator, for redaction and public receivers to hide, whether or not
// it adds it to m.
func NoteIdentities(m APMessage, ids ...Identity) {
	if seen, ok := m[SeenKey].(*[]Identity); ok {
		*seen = append(*seen, ids...)
	}
}

// SelectAnnotated selects among the fields an annotator added to m, after
// noting what they say names the aircraft: redaction has to know that even if
// it is not selected.
func SelectAnnotated(m, added APMessage, selected []string) {
	NoteIdentities(m, Identities(added)...)
	SelectFields(added, selected)
}

// Identities is what the fields of m, the annotators' included, say names this
// aircraft, its flight, and who owns or flies it.
func Identities(m APMessage) (found []Identity) {
	for key, value := range m {
		s, _ := value.(string)
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		named := func(names ...string) bool {
			return slices.ContainsFunc(names, func(name string) bool { return hasFieldName(key, name) })
		}
		switch {
		case IsOwnerField(key):
			found = append(found, Identity{Owner: s})
		case named("TailCode", "AircraftTailCode", "Registration"):
			found = append(found, Identity{Tail: s})
		case named("Flight", "FlightNumber", "FlightNumberICAO", "FlightNumberIATA", "Callsign", "CallsignICAO", "CallsignIATA"):
			found = append(found, Identity{Flight: s})
		case named("ICAO", "AircraftHexCode", "Hex", "HexCode", "ModeS"):
			found = append(found, Identity{ICAO: s})
		}
	}
	return found
}

// IsOwnerField tells whether a field holds the name of an aircraft's owner or
// of who operates it or the flight. A new lookup that returns one is added here.
func IsOwnerField(key string) bool {
	return slices.ContainsFunc([]string{
		"Owner", "RegisteredOwner", "Operator", "AircraftOwnerOperator",
		"Airline", "FlightAirline", "AirlineName", "Airline.Name",
	}, func(name string) bool { return hasFieldName(key, name) })
}
