package main

import (
	"testing"

	"sigs.k8s.io/yaml"
)

func TestFieldConditions(t *testing.T) {
	m := APMessage{"ACARSProcessor.Label": "H1", "Made.Count": int64(5), "Made.Text": "", "Made.Name": "made up 12"}
	compiledPattern(t, `up \d+$`)
	one := func(field, op, value string, values ...string) BuiltinFilter {
		return BuiltinFilter{Fields: []FieldCondition{{field, op, value, values}}}
	}
	checkFilters(t, map[string]filterCase{
		"eq":                {one("ACARSProcessor.Label", "eq", "H1"), m, false},
		"eq other":          {one("ACARSProcessor.Label", "eq", "h1"), m, true},
		"eq number":         {one("Made.Count", "eq", "5"), m, false},
		"in":                {one("ACARSProcessor.Label", "in", "", "SA", "H1"), m, false},
		"not in":            {one("ACARSProcessor.Label", "in", "", "SA"), m, true},
		"regex":             {one("Made.Name", "regex", `up \d+$`), m, false},
		"gt":                {one("Made.Count", "gt", "4"), m, false},
		"gt equal":          {one("Made.Count", "gt", "5"), m, true},
		"gte":               {one("Made.Count", "gte", "5"), m, false},
		"lt":                {one("Made.Count", "lt", "5"), m, true},
		"lte":               {one("Made.Count", "lte", "5"), m, false},
		"number from text":  {one("Made.Name", "gt", "1"), m, true},
		"nonempty":          {one("Made.Name", "nonempty", ""), m, false},
		"empty":             {one("Made.Text", "nonempty", ""), m, true},
		"missing":           {one("Made.Missing", "lt", "5"), m, true},
		"missing, inverted": {BuiltinFilter{Invert: true, Fields: []FieldCondition{{"Made.Missing", "nonempty", "", nil}}}, m, false},
		"all must hold": {BuiltinFilter{Fields: []FieldCondition{
			{"Made.Count", "gt", "1", nil}, {"Made.Count", "gt", "9", nil}}}, m, true},
	})
}

func TestFieldConditionsAreChecked(t *testing.T) {
	for name, c := range map[string]FieldCondition{
		"no field": {"", "nonempty", "", nil}, "operator": {"a", "about", "1", nil},
		"no value": {"a", "eq", "", nil}, "not a number": {"a", "gt", "many", nil},
		"no values": {"a", "in", "", nil},
	} {
		if len(checkFilter(BuiltinFilter{Fields: []FieldCondition{c}})) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A number in the file is read as the text of the value.
func TestFieldConditionNumberFromYAML(t *testing.T) {
	var f BuiltinFilter
	if err := yaml.Unmarshal([]byte("Fields: [{Field: a, Op: gt, Value: 5.5}]"), &f); err != nil || f.Fields[0].Value != "5.5" {
		t.Fatal(f, err)
	}
}
