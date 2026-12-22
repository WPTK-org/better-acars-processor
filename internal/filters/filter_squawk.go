package filters

import (
	"slices"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// The emergency states an ADS-B receiver reports.
var emergencyStates = []string{"none", "general", "lifeguard", "minfuel", "nordo", "unlawful", "downed", "reserved"}

// annotated is the values annotators added under a name, such as Squawk, in
// lower case.
func annotated(m core.APMessage, name string) (values []string) {
	for key, value := range m {
		if s, ok := value.(string); ok && s != "" && strings.HasSuffix(key, "."+name) {
			values = append(values, strings.ToLower(s))
		}
	}
	return values
}

// oneOfAnnotated filters unless an annotator's value under name is in wanted.
func oneOfAnnotated(m core.APMessage, name string, wanted []string) (bool, string, error) {
	values := annotated(m, name)
	if len(values) == 0 {
		return false, name + " field was empty", core.ErrNoData
	}
	return !slices.ContainsFunc(values, func(v string) bool {
		return slices.ContainsFunc(wanted, func(w string) bool { return strings.EqualFold(w, v) })
	}), "", nil
}

func init() {
	BuiltinFilterFunctions["Squawks"] = func(f BuiltinFilter, m core.APMessage) (bool, string, error) {
		return oneOfAnnotated(m, "Squawk", f.Squawks)
	}
	BuiltinFilterFunctions["EmergencyStatus"] = func(f BuiltinFilter, m core.APMessage) (bool, string, error) {
		return oneOfAnnotated(m, "Emergency", f.EmergencyStatus)
	}
}
