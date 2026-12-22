package annotators

import (
	"encoding/json"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
)

// databaseFlags is what readsb's aircraft database says of an aircraft.
type databaseFlags struct {
	Military, Interesting, PIA, LADD bool
}

// databaseFlagFields makes the flag fields from an aircraft as received. There
// are none if nothing shows that a database knows the aircraft: readsb leaves
// dbFlags out when there is none to set, and also when it has no database.
func databaseFlagFields(annotator string, source map[string]json.RawMessage) core.APMessage {
	var flags int
	if json.Unmarshal(source["dbFlags"], &flags) != nil && source["r"] == nil {
		return core.APMessage{}
	}
	return core.FormatAsAPMessage(databaseFlags{flags&1 != 0, flags&2 != 0, flags&4 != 0, flags&8 != 0}, annotator)
}

func init() {
	filters.BuiltinFilterFunctions["Military"] = func(f filters.BuiltinFilter, m core.APMessage) (bool, string, error) {
		return core.Flagged(m, "Military", *f.Military)
	}
	filters.BuiltinFilterFunctions["Interesting"] = func(f filters.BuiltinFilter, m core.APMessage) (bool, string, error) {
		return core.Flagged(m, "Interesting", *f.Interesting)
	}
}
