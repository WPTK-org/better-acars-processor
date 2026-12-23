package annotators

import (
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// RecordedRow adds the fields an annotator module recorded earlier to m, as the
// module itself would have, and returns m with the module's trace row. The row
// has no time: nothing was looked up.
func RecordedRow(module string, m core.APMessage, fields map[string]any) (core.APMessage, core.TraceRow) {
	have := make(map[string]any, len(m))
	for key, value := range m {
		have[key] = value
	}
	m = core.MergeAPMessages(m, core.APMessage(fields))
	row := addedRow(module, time.Now(), have, m)
	row.Ms = nil
	return m, row
}
