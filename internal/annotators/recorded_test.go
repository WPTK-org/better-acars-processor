package annotators

import (
	"encoding/json"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// What a module records and what a replay reads back are the same to the
// helpers the filters use, also for a whole number: the distance and altitude
// fields are float64 in the module (annotators.go) and in JSON alike.
func TestRecordedFieldsReadLikeLiveOnes(t *testing.T) {
	name := "AircraftDistanceNm"
	live := core.APMessage{core.ACARSProcessorPrefix + name: float64(120)}
	data, err := json.Marshal(live)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	got, _ := RecordedRow("Made", core.APMessage{}, fields)
	if a, b := core.GetAPMessageCommonFieldAsFloat64(live, name), core.GetAPMessageCommonFieldAsFloat64(got, name); a != 120 || a != b {
		t.Errorf("live reads %v, recorded %v", a, b)
	}
}
