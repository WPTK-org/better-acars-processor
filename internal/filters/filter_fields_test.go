package filters_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"sigs.k8s.io/yaml"
)

func TestFieldConditions(t *testing.T) {
	m := core.APMessage{"ACARSProcessor.Label": "H1", "Made.Count": int64(5), "Made.Text": "", "Made.Name": "made up 12"}
	testutil.CompiledPattern(t, `up \d+$`)
	one := func(field, op, value string, values ...string) filters.BuiltinFilter {
		return filters.BuiltinFilter{Fields: []filters.FieldCondition{{Field: field, Op: op, Value: value, Values: values}}}
	}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"eq":                {Filter: one("ACARSProcessor.Label", "eq", "H1"), M: m, Want: false},
		"eq other":          {Filter: one("ACARSProcessor.Label", "eq", "h1"), M: m, Want: true},
		"eq number":         {Filter: one("Made.Count", "eq", "5"), M: m, Want: false},
		"in":                {Filter: one("ACARSProcessor.Label", "in", "", "SA", "H1"), M: m, Want: false},
		"not in":            {Filter: one("ACARSProcessor.Label", "in", "", "SA"), M: m, Want: true},
		"regex":             {Filter: one("Made.Name", "regex", `up \d+$`), M: m, Want: false},
		"gt":                {Filter: one("Made.Count", "gt", "4"), M: m, Want: false},
		"gt equal":          {Filter: one("Made.Count", "gt", "5"), M: m, Want: true},
		"gte":               {Filter: one("Made.Count", "gte", "5"), M: m, Want: false},
		"lt":                {Filter: one("Made.Count", "lt", "5"), M: m, Want: true},
		"lte":               {Filter: one("Made.Count", "lte", "5"), M: m, Want: false},
		"number from text":  {Filter: one("Made.Name", "gt", "1"), M: m, Want: true},
		"nonempty":          {Filter: one("Made.Name", "nonempty", ""), M: m, Want: false},
		"empty":             {Filter: one("Made.Text", "nonempty", ""), M: m, Want: true},
		"missing":           {Filter: one("Made.Missing", "lt", "5"), M: m, Want: true},
		"missing, inverted": {Filter: filters.BuiltinFilter{Invert: true, Fields: []filters.FieldCondition{{Field: "Made.Missing", Op: "nonempty", Value: "", Values: nil}}}, M: m, Want: false},
		"all must hold": {Filter: filters.BuiltinFilter{Fields: []filters.FieldCondition{
			{Field: "Made.Count", Op: "gt", Value: "1", Values: nil}, {Field: "Made.Count", Op: "gt", Value: "9", Values: nil}}}, M: m, Want: true},
	})
}

// A true or false field is compared with every word that YAML takes for a switch.
// They are the text of Value now, and were true or false before.
func TestFieldConditionsTakeTheWordsOfASwitch(t *testing.T) {
	m := core.APMessage{"Made.On": true, "Made.Off": false, "Made.Text": "yes", "Made.Word": "true"}
	holds := func(field, op, word string) bool {
		c := filters.FieldCondition{Field: field, Op: op, Value: word}
		if op == "in" {
			c.Value, c.Values = "", []string{"H1", word}
		}
		stops, _, err := filters.BuiltinFilterFunctions["Fields"](filters.BuiltinFilter{Fields: []filters.FieldCondition{c}}, m)
		if err != nil {
			t.Fatal(err)
		}
		return !stops
	}
	for field, words := range map[string]string{
		"Made.On":  "y Y yes Yes YES on On ON true True TRUE",
		"Made.Off": "n N no No NO off Off OFF false False FALSE",
	} {
		other := map[string]string{"Made.On": "Made.Off", "Made.Off": "Made.On"}[field]
		for word := range strings.FieldsSeq(words) {
			for _, op := range []string{"eq", "in"} {
				if !holds(field, op, word) || holds(other, op, word) {
					t.Errorf("%s %s: %v on the field, %v on the other", op, word, holds(field, op, word), holds(other, op, word))
				}
			}
		}
	}
	// Text stays text, and no other word is a switch.
	if holds("Made.Word", "eq", "yes") || holds("Made.Text", "eq", "true") || holds("Made.On", "eq", "1") || holds("Made.On", "eq", "tRUE") {
		t.Error("a word was taken for another")
	}
}

func TestFieldConditionsAreChecked(t *testing.T) {
	for name, c := range map[string]filters.FieldCondition{
		"no field": {Field: "", Op: "nonempty", Value: "", Values: nil}, "operator": {Field: "a", Op: "about", Value: "1", Values: nil},
		"no value": {Field: "a", Op: "eq", Value: "", Values: nil}, "not a number": {Field: "a", Op: "gt", Value: "many", Values: nil},
		"no values": {Field: "a", Op: "in", Value: "", Values: nil},
	} {
		if len(filters.CheckFilter(filters.BuiltinFilter{Fields: []filters.FieldCondition{c}})) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A number in the file is read as the text of the value.
func TestFieldConditionNumberFromYAML(t *testing.T) {
	var f filters.BuiltinFilter
	if err := yaml.Unmarshal([]byte("Fields: [{Field: a, Op: gt, Value: 5.5}]"), &f); err != nil || f.Fields[0].Value != "5.5" {
		t.Fatal(f, err)
	}
}

// Text that looks like a number is still text: these addresses and codes differ.
func TestFieldConditionsCompareTextAsText(t *testing.T) {
	m := core.APMessage{"Made.Hex": "00E100", "Made.Code": "0700", "Made.Number": 136.95}
	one := func(field, op, value string, values ...string) filters.BuiltinFilter {
		return filters.BuiltinFilter{Fields: []filters.FieldCondition{{Field: field, Op: op, Value: value, Values: values}}}
	}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"hex":          {Filter: one("Made.Hex", "eq", "00E200"), M: m, Want: true},
		"hex same":     {Filter: one("Made.Hex", "eq", "00E100"), M: m, Want: false},
		"leading zero": {Filter: one("Made.Code", "eq", "700"), M: m, Want: true},
		"in":           {Filter: one("Made.Code", "in", "", "700", "7e2"), M: m, Want: true},
		"number":       {Filter: one("Made.Number", "eq", "136.950"), M: m, Want: false},
		"ordered":      {Filter: one("Made.Code", "gt", "699"), M: m, Want: false},
	})
}

// 0 under the old name of the signal level is a value too.
func TestZeroSignalUnderItsOldNameIsAValue(t *testing.T) {
	m := core.APMessage{core.ACARSProcessorPrefix + "SignalLeveldBm": 0.0}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{"old name": {Filter: filters.BuiltinFilter{Fields: []filters.FieldCondition{
		{Field: core.ACARSProcessorPrefix + "SignalLeveldBm", Op: "lt", Value: "5", Values: nil}}}, M: m, Want: false}})
}
