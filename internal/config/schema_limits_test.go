package config_test

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"gopkg.in/yaml.v3"
)

// schema.json is what an editor holds a config against, and what the page is
// made of. These tests hold it against the loader: neither may refuse what the
// other takes.

// Only a circle needs a radius above 0, which a schema cannot say.
const radiusOfAZone = "Steps.[].Filter.Geofence.Zones.[].RadiusNm"

type schemaPart struct {
	path   []string // "[]" is an item of a list
	schema map[string]any
}

func (p schemaPart) String() string { return strings.Join(p.path, ".") }

// Some settings are looked at only together with others of their block.
var besideOf = map[string]map[string]any{
	"Digest":                            {"Schedule": "weekly"},
	"Steps.[].Filter.Builtin.Fields.[]": {"Field": "ACARSProcessor.Kind"},
	"Steps.[].Filter.Builtin.PreviousMessageSimilarity": {"DontFilterIfLonger": true},
	"Steps.[].Filter.LLM":                               {"Provider": "azure"},
	"Steps.[].Annotate.LLM":                             {"Provider": "azure"},
	"Steps.[].Filter.Geofence.Zones.[]":                 {"Name": "home", "Center": "1,2"},
}

// document is a config with only this part in it, and what it is looked at with.
func (p schemaPart) document(t *testing.T, value any) string {
	t.Helper()
	for i, name := range slices.Backward(p.path) {
		if name == "[]" {
			value = []any{value}
			continue
		}
		block := map[string]any{name: value}
		for other, text := range besideOf[strings.Join(p.path[:i], ".")] {
			if other != name {
				block[other] = text
			}
		}
		value = block
	}
	text, err := yaml.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// complaints are the errors and the warnings of loading a config that holds only
// this part.
func (p schemaPart) complaints(t *testing.T, value any) (errs, warnings []string) {
	t.Helper()
	_, warnings, err := config.Parse([]byte(p.document(t, value)), t.TempDir(), config.Options{Sandbox: true, Name: "config.yaml"})
	if err != nil {
		errs = strings.Split(strings.TrimPrefix(err.Error(), "bad option in config.yaml:\n"), "\n")
	}
	return errs, warnings
}

// schemaParts are the objects and the single settings of schema.json.
func schemaParts(t *testing.T) (objects, settings []schemaPart) {
	t.Helper()
	data, err := os.ReadFile("../../schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	var walk func(s map[string]any, path []string)
	walk = func(s map[string]any, path []string) {
		for {
			name, isRef := s["$ref"].(string)
			if !isRef {
				break
			}
			s = root["$defs"].(map[string]any)[strings.TrimPrefix(name, "#/$defs/")].(map[string]any)
		}
		switch s["type"] {
		case "object":
			objects = append(objects, schemaPart{path, s})
			properties, _ := s["properties"].(map[string]any)
			for name, property := range properties {
				// Unless is a second Builtin, and the receivers of the digest are those of a step.
				if at := append(slices.Clone(path), name); !slices.Contains([]string{"Steps.[].Filter.Unless", "Digest.Send"}, strings.Join(at, ".")) {
					walk(property.(map[string]any), at)
				}
			}
		case "array":
			walk(s["items"].(map[string]any), append(slices.Clone(path), "[]"))
		default:
			settings = append(settings, schemaPart{path, s})
		}
	}
	walk(root, nil)
	if len(objects) < 50 || len(settings) < 300 {
		t.Fatalf("only %d objects and %d settings found in schema.json", len(objects), len(settings))
	}
	return objects, settings
}

// newOnes are the lines of got that are not in before.
func newOnes(got, before []string) []string {
	return slices.DeleteFunc(slices.Clone(got), func(line string) bool { return slices.Contains(before, line) })
}

func TestSchemaNumbersHaveTheLimitsOfTheLoader(t *testing.T) {
	_, settings := schemaParts(t)
	for _, p := range settings {
		if p.schema["type"] != "integer" && p.schema["type"] != "number" {
			continue
		}
		low, hasLow := p.schema["minimum"].(float64)
		high, hasHigh := p.schema["maximum"].(float64)
		above, hasAbove := p.schema["exclusiveMinimum"].(float64)
		values := []float64{-1, 0, 1, 2, 61, 101, 256, 361, 2001, 70_000, 5_000_000}
		if hasHigh {
			values = append(values, high, high+1)
		}
		one, _ := p.complaints(t, 1)
		for _, v := range values {
			allowed := (!hasLow || v >= low) && (!hasHigh || v <= high) && (!hasAbove || v > above)
			errs, _ := p.complaints(t, v)
			refused := newOnes(errs, one)
			switch {
			case allowed && len(refused) > 0 && (p.String() != radiusOfAZone || v != 0):
				t.Errorf("%s: the schema allows %.0f, and the loader says %q", p, v, refused)
			// Telegram has no such topic, and says so itself.
			case !allowed && len(refused) == 0 && p.String() != "Steps.[].Send.Telegram.MessageThreadID":
				t.Errorf("%s: the schema refuses %.0f, and the loader takes it", p, v)
			}
		}
	}
}

// A zone is a circle or a polygon, and a polygon that says it has no radius loads.
func TestSchemaTakesAPolygonWithARadiusOfZero(t *testing.T) {
	_, settings := schemaParts(t)
	for _, p := range settings {
		if p.String() != radiusOfAZone {
			continue
		}
		if errs, _ := (schemaPart{path: p.path[:len(p.path)-1]}).complaints(t, map[string]any{"Name": "home", "RadiusNm": 0, "Polygon": []string{"1,2", "3,4", "1,4"}}); len(errs) > 0 {
			t.Errorf("the loader says %q", errs)
		}
		if _, above := p.schema["exclusiveMinimum"]; above || p.schema["minimum"] != 0.0 {
			t.Errorf("the schema does not take 0: %v", p.schema)
		}
		return
	}
	t.Error("no radius found in schema.json")
}

func TestSchemaChoicesAreThoseOfTheLoader(t *testing.T) {
	_, settings := schemaParts(t)
	for _, p := range settings {
		choices, _ := p.schema["enum"].([]any)
		if len(choices) == 0 {
			continue
		}
		const none = "none of them"
		errs, _ := p.complaints(t, none)
		first, _ := p.complaints(t, choices[0])
		refusals := newOnes(errs, first)
		if len(refusals) == 0 {
			t.Errorf("%s: the loader takes a text that is not in the schema's list", p)
		}
		// A choice may still need another setting, which is another complaint.
		for _, choice := range choices {
			errs, _ := p.complaints(t, choice)
			for _, refusal := range refusals {
				if line := strings.ReplaceAll(refusal, none, choice.(string)); slices.Contains(errs, line) {
					t.Errorf("%s: the schema lists %v, and the loader says %q", p, choice, line)
				}
			}
		}
	}
}

func TestSchemaRequiresOnlyWhatTheLoaderNeeds(t *testing.T) {
	objects, _ := schemaParts(t)
	for _, p := range objects {
		if p.String() == "Steps.[].Send.Webhook.Headers.[]" {
			continue // the loader does not look at a header, and half of one is of no use
		}
		required, _ := p.schema["required"].([]any)
		properties, _ := p.schema["properties"].(map[string]any)
		whole := map[string]any{}
		for _, name := range required {
			property := properties[name.(string)].(map[string]any)
			if _, has := property["default"]; has {
				t.Errorf("%s: %v is required, and has a default", p, name)
			}
			whole[name.(string)] = sampleOf(property)
		}
		wholeErrs, wholeWarnings := p.complaints(t, whole)
		for _, name := range required {
			part := maps.Clone(whole)
			delete(part, name.(string))
			errs, warnings := p.complaints(t, part)
			if len(newOnes(errs, wholeErrs)) == 0 && len(newOnes(warnings, wholeWarnings)) == 0 {
				t.Errorf("%s: the schema requires %v, and the loader says nothing without it", p, name)
			}
		}
	}
}

// sampleOf is a value for a setting that the schema requires.
func sampleOf(property map[string]any) any {
	if choices, _ := property["enum"].([]any); len(choices) > 0 {
		return choices[0]
	}
	switch property["type"] {
	case "string":
		return "x"
	case "boolean":
		return true
	case "integer", "number":
		return 1
	case "array":
		return []any{map[string]any{}}
	}
	return map[string]any{}
}
