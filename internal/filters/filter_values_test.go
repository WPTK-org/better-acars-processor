package filters

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

func TestSignalLevelZeroIsNotReported(t *testing.T) {
	p := core.ACARSProcessorPrefix
	m := core.APMessage{p + "SignalLeveldB": 0.0}
	for name, f := range map[string]BuiltinFilter{
		"expression": {Expression: "SignalLeveldB < -10 or SignalLeveldB >= -10"},
		"field":      {Fields: []FieldCondition{{Field: p + "SignalLeveldB", Op: "gt", Value: "-20"}}},
		"nonempty":   {Fields: []FieldCondition{{Field: p + "SignalLeveldB", Op: "nonempty"}}},
	} {
		if drop, _, err := f.Filter(nil, m); err != nil || !drop {
			t.Errorf("%s: kept, %v", name, err)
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
