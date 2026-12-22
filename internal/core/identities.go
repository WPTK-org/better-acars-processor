package core

import (
	"slices"
	"strings"
)

// The key under which the pipeline gives annotators the place to note what
// they found about the aircraft. It is there only while they run.
const SeenKey = "\x00identities"

// NoteIdentities notes what an annotator saw that names the aircraft or flight,
// for redaction to hide, whether or not it adds it to m.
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
// aircraft and flight.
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
