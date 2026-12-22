package filters

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// FieldCondition is one thing a field of the message has to be.
type FieldCondition struct {
	// The field, such as ACARSProcessor.Label. One the message does not have meets no condition.
	Field string `jsonschema:"required,example=ACARSProcessor.Label" default:"ACARSProcessor.Label"`
	// eq (equal to Value), in (equal to one of Values), regex (Value matches), gt, gte, lt, lte (a number compared with Value) or nonempty. eq and in compare numbers where the field holds a number, and text exactly otherwise.
	Op string `jsonschema:"required,enum=eq,enum=in,enum=regex,enum=gt,enum=gte,enum=lt,enum=lte,enum=nonempty" default:"eq"`
	// What the field is compared with.
	Value string `json:",omitempty" default:"H1"`
	// The values for in.
	Values []string `json:",omitempty"`
}

var fieldOps = []string{"eq", "in", "regex", "gt", "gte", "lt", "lte", "nonempty"}

// holds reports whether the message meets the condition.
func (c FieldCondition) holds(m core.APMessage) (bool, error) {
	v, ok := m[c.Field]
	text := core.AsText(v)
	if !ok || v == nil {
		return false, nil
	}
	have, isNumber := core.ToFloat(v)
	if isNumber && unreported(c.Field, have) {
		return false, nil
	}
	// A number is compared as a number: 136.950 is 136.95. Text stays text, as
	// the addresses 00E100 and 00E200 are not the same.
	_, isText := v.(string)
	equals := func(value string) bool {
		if want, ok := core.ToFloat(value); ok && isNumber && !isText {
			return have == want
		}
		return text == value
	}
	switch c.Op {
	case "eq":
		return equals(c.Value), nil
	case "in":
		return slices.ContainsFunc(c.Values, equals), nil
	case "regex":
		exp := core.CompiledRegexes[c.Value]
		if exp == nil {
			return false, fmt.Errorf("regex %q was not compiled", c.Value)
		}
		return exp.MatchString(text), nil
	case "nonempty":
		return strings.TrimSpace(text) != "", nil
	}
	want, wantNumber := core.ToFloat(c.Value)
	if !isNumber || !wantNumber {
		return false, nil
	}
	switch c.Op {
	case "gt":
		return have > want, nil
	case "gte":
		return have >= want, nil
	case "lt":
		return have < want, nil
	case "lte":
		return have <= want, nil
	}
	return false, fmt.Errorf("unknown operator %q", c.Op)
}

// unreported tells whether a field holds a signal level of 0, which is what a
// message has when the decoder gave none.
func unreported(field string, value float64) bool {
	name := field[strings.LastIndexByte(field, '.')+1:]
	return value == 0 && slices.Contains([]string{SignalField, "SignalLeveldBm", "SignaldBm", "SignalLevel"}, name)
}

// check reports a condition that cannot do what it says.
func (c FieldCondition) check() error {
	switch {
	case c.Field == "":
		return errors.New("no Field is set")
	case !slices.Contains(fieldOps, c.Op):
		return fmt.Errorf("the Op %q is not one of %s", c.Op, strings.Join(fieldOps, ", "))
	case c.Op == "in" && len(c.Values) == 0:
		return errors.New("the Values list is empty")
	case c.Op != "in" && c.Op != "nonempty" && c.Value == "":
		return fmt.Errorf("Value is needed with %s", c.Op) //nolint:staticcheck // the text is what users see
	}
	if _, ok := core.ToFloat(c.Value); !ok && slices.Contains([]string{"gt", "gte", "lt", "lte"}, c.Op) {
		return fmt.Errorf("Value %q is not a number", c.Value) //nolint:staticcheck // the text is what users see
	}
	return nil
}

func init() {
	BuiltinFilterFunctions["Fields"] = func(f BuiltinFilter, m core.APMessage) (bool, string, error) {
		for _, c := range f.Fields {
			holds, err := c.holds(m)
			if err != nil {
				return false, c.Field, err
			}
			if !holds {
				return true, c.Field, nil
			}
		}
		return false, "", nil
	}
}
