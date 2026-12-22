package main

import (
	"encoding/json"
)

// databaseFlags is what readsb's aircraft database says of an aircraft.
type databaseFlags struct {
	Military, Interesting, PIA, LADD bool
}

// databaseFlagFields makes the flag fields from an aircraft as received. There
// are none if nothing shows that a database knows the aircraft: readsb leaves
// dbFlags out when there is none to set, and also when it has no database.
func databaseFlagFields(annotator string, source map[string]json.RawMessage) APMessage {
	var flags int
	if json.Unmarshal(source["dbFlags"], &flags) != nil && source["r"] == nil {
		return APMessage{}
	}
	return FormatAsAPMessage(databaseFlags{flags&1 != 0, flags&2 != 0, flags&4 != 0, flags&8 != 0}, annotator)
}

func init() {
	BuiltinFilterFunctions["Military"] = func(f BuiltinFilter, m APMessage) (bool, string, error) {
		return flagged(m, "Military", *f.Military)
	}
	BuiltinFilterFunctions["Interesting"] = func(f BuiltinFilter, m APMessage) (bool, string, error) {
		return flagged(m, "Interesting", *f.Interesting)
	}
}
