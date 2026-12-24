package config

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// The loader decodes with YAML 1.1 rules and types a value before it knows what
// setting it is for: digits lose a leading zero, and no is false in a text too.
// The checks, the views and the edits read with YAML 1.2 rules. So each value is
// read here as the setting it is for, once, for all of them.

// oldSwitches are the words that are true or false in YAML 1.1 only.
var oldSwitches = map[string]string{
	"y": "true", "Y": "true", "yes": "true", "Yes": "true", "YES": "true", "on": "true", "On": "true", "ON": "true",
	"n": "false", "N": "false", "no": "false", "No": "false", "NO": "false", "off": "false", "Off": "false", "OFF": "false",
}

// valueCheck reads the values of a config as the settings they are for.
type valueCheck struct {
	// report says that a value of another kind is an error, and is left unset.
	report bool
	errs   []error
	// changed is set when the tree is not what the decoder makes of the text.
	changed bool
}

// wrongKind is a value that its setting cannot hold.
type wrongKind struct{ message string }

func (e *wrongKind) Error() string { return e.message }

// read reads n, the value at path, as a setting of type t. example is a value the
// setting can have.
func (c *valueCheck) read(n *yaml.Node, t reflect.Type, path []any, example string) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null" {
		return
	}
	switch t.Kind() {
	case reflect.Struct:
		if n.Kind == yaml.MappingNode {
			ms := members(t, "")
			for i := 0; i+1 < len(n.Content); i += 2 {
				if m, ok := find(ms, n.Content[i].Value); ok {
					c.read(n.Content[i+1], m.Field.Type, append(slicesClip(path), m.Name), m.Field.Tag.Get("default"))
				}
			}
			return
		}
	case reflect.Map:
		if n.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(n.Content); i += 2 {
				name := n.Content[i]
				if _, changed := readScalar(name, t.Key()); changed {
					c.changed = true
				}
				c.read(n.Content[i+1], t.Elem(), append(slicesClip(path), name.Value), "")
			}
			return
		}
	case reflect.Slice:
		if n.Kind == yaml.SequenceNode {
			for i, child := range n.Content {
				c.read(child, t.Elem(), append(slicesClip(path), i), "")
			}
			return
		}
	default:
		if fits, changed := readScalar(n, t); fits {
			c.changed = c.changed || changed
			return
		}
	}
	if !c.report {
		return
	}
	c.errs = append(c.errs, &wrongKind{fmt.Sprintf("line %d: %s must be %s", n.Line, settingText(path), kindText(n, t, example))})
	*n = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null", Line: n.Line, Column: n.Column}
	c.changed = true
}

// plain tells whether a scalar is typed by what it says, and not text because
// it is in quotes or in a block.
func plain(n *yaml.Node) bool {
	const text = yaml.DoubleQuotedStyle | yaml.SingleQuotedStyle | yaml.LiteralStyle | yaml.FoldedStyle
	return n.Style&text == 0 || n.Style&yaml.TaggedStyle != 0
}

// readScalar makes n what a setting of type t is given for it. fits is false
// for a value the setting cannot hold, which is left as it is. changed says that
// the decoder would have made another value of it.
func readScalar(n *yaml.Node, t reflect.Type) (fits, changed bool) {
	if n.Kind != yaml.ScalarNode {
		return false, false
	}
	tag := n.ShortTag()
	switch t.Kind() {
	case reflect.String:
		if plain(n) && (slices.Contains([]string{"!!int", "!!float", "!!bool", "!!timestamp"}, tag) || oldSwitches[n.Value] != "") {
			n.Tag, n.Style = "!!str", yaml.DoubleQuotedStyle
			return true, true
		}
		return true, false
	case reflect.Bool:
		if value := oldSwitches[n.Value]; value != "" && plain(n) {
			n.Tag, n.Value, n.Style = "!!bool", value, 0
			return true, false
		}
		return tag == "!!bool" && plain(n) && n.Decode(new(bool)) == nil, false
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		var number any
		if tag != "!!int" && tag != "!!float" || !plain(n) || n.Decode(&number) != nil {
			return false, false
		}
		// As the decoder does it, so that 10.0 is a whole number and infinity is none.
		text, err := json.Marshal(number)
		if err != nil || json.Unmarshal(text, reflect.New(t).Interface()) != nil {
			return false, false
		}
		if tag == "!!float" && t.Kind() != reflect.Float32 && t.Kind() != reflect.Float64 {
			n.Tag, n.Value, n.Style = "!!int", string(text), 0
		}
		return true, false
	}
	return false, false
}

// kindText says what a setting of type t takes, for the value n that is not it.
func kindText(n *yaml.Node, t reflect.Type, example string) string {
	switch t.Kind() {
	case reflect.Struct:
		return "settings, each written as NAME: value"
	case reflect.Map:
		return "names with a value, each written as NAME: value"
	case reflect.Slice:
		if item(t.Elem()).Kind() == reflect.Struct {
			return "a list, with a - before each entry"
		}
		if !strings.HasPrefix(example, "[") {
			example = "[a, b]"
		}
		return "a list, such as " + example
	case reflect.String:
		return "text: put quotes around it"
	}
	kind := "true or false"
	switch t.Kind() {
	case reflect.Bool:
	case reflect.Float32, reflect.Float64:
		kind = "a number"
	default:
		kind = "a whole number"
		if f, err := strconv.ParseFloat(n.Value, 64); err == nil && f == math.Trunc(f) && plain(n) {
			return "a smaller number"
		}
	}
	if bare := (yaml.Node{Kind: yaml.ScalarNode, Value: n.Value}); n.Kind == yaml.ScalarNode && !plain(n) {
		if fits, _ := readScalar(&bare, t); fits {
			kind += ", without quotes"
		}
	}
	return kind
}

// settingText names the setting at path, with its step counted from 1.
func settingText(path []any) string {
	if len(path) > 1 && isSteps(path[0]) {
		if i, ok := path[1].(int); ok {
			return strings.TrimSuffix(fmt.Sprintf("step %d: %s", i+1, pathText(path[2:])), ": ")
		}
	}
	return pathText(path)
}

// readAsSettings makes every value under root, the tree of a config, what the
// loader gives the setting it is for. One that its setting cannot hold stays.
func readAsSettings(root *yaml.Node) {
	(&valueCheck{}).read(root, reflect.TypeFor[Config](), nil, "")
}
