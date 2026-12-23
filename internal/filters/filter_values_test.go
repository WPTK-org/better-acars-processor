package filters

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// 0 dB is a level, as the trace head has it. A message with no level has none:
// the expression reads NaN and the field condition does not hold.
func TestSignalLevelZeroIsAValue(t *testing.T) {
	p := core.ACARSProcessorPrefix
	for name, f := range map[string]BuiltinFilter{
		"expression": {Expression: "SignalLeveldB == 0"},
		"field":      {Fields: []FieldCondition{{Field: p + "SignalLeveldB", Op: "gt", Value: "-20"}}},
		"nonempty":   {Fields: []FieldCondition{{Field: p + "SignalLeveldB", Op: "nonempty"}}},
	} {
		// The conditions say what makes a message drop: the ones that hold keep it.
		if drop, _, err := f.Filter(nil, core.APMessage{p + "SignalLeveldB": 0.0}); err != nil || drop {
			t.Errorf("%s, level 0: dropped %v, %v", name, drop, err)
		}
		if drop, _, err := f.Filter(nil, core.APMessage{}); err != nil || !drop {
			t.Errorf("%s, no level: dropped %v, %v", name, drop, err)
		}
	}
}

func TestFieldsCompareNumbersAsNumbers(t *testing.T) {
	m := core.APMessage{"x.Frequency": 136.95, "x.Text": "A1"}
	for name, c := range map[string]struct {
		condition FieldCondition
		drop      bool
	}{
		"eq":       {FieldCondition{Field: "x.Frequency", Op: "eq", Value: "136.950"}, false},
		"in":       {FieldCondition{Field: "x.Frequency", Op: "in", Values: []string{"131.550", "136.950"}}, false},
		"other":    {FieldCondition{Field: "x.Frequency", Op: "eq", Value: "136.9"}, true},
		"not text": {FieldCondition{Field: "x.Text", Op: "eq", Value: "a1"}, true},
	} {
		if drop, _, _ := (BuiltinFilter{Fields: []FieldCondition{c.condition}}).Filter(nil, m); drop != c.drop {
			t.Errorf("%s: dropped %t", name, drop)
		}
	}
}
