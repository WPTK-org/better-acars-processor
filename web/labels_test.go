package web

import (
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
)

// These tests hold labels.json to the schema and to the program: the words of the Pipeline page are checked here, so
// a setting or a condition added later cannot ship without them.

type schemaNode struct {
	Type       string                `json:"type"`
	Enum       []any                 `json:"enum"`
	Properties map[string]schemaNode `json:"properties"`
	Items      *schemaNode           `json:"items"`
	Ref        string                `json:"$ref"`
	Deprecated bool                  `json:"x-deprecated"`
	Modules    []string              `json:"x-modules"`
}

type schemaFile struct {
	Defs map[string]schemaNode `json:"$defs"`
}

type moduleWords struct {
	Label string `json:"label"`
	About string `json:"about"`
}

type valueNote struct {
	Kind string            `json:"kind"`
	Text string            `json:"text"`
	When map[string]string `json:"when"`
}

type labelsFile struct {
	Labels     map[string]string               `json:"labels"`
	Values     map[string]map[string]string    `json:"values"`
	Summary    map[string]string               `json:"summary"`
	Reasons    map[string]string               `json:"reasons"`
	Modules    map[string]moduleWords          `json:"modules"`
	ValueNotes map[string]map[string]valueNote `json:"valueNotes"`
}

func loadSchema(t *testing.T) schemaFile {
	t.Helper()
	data, err := os.ReadFile("../schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var s schemaFile
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func loadLabels(t *testing.T) labelsFile {
	t.Helper()
	var l labelsFile
	if err := json.Unmarshal([]byte(read(t, "assets/labels.json")), &l); err != nil {
		t.Fatal(err)
	}
	return l
}

// walk lists the label key of every setting that is not deprecated: "Def.Prop", and "Def.Prop.Sub" inside a part
// that has its own properties and no definition.
func walk(prefix string, props map[string]schemaNode, out map[string]schemaNode) {
	for name, p := range props {
		if p.Deprecated {
			continue
		}
		key := prefix + "." + name
		out[key] = p
		if p.Ref == "" && len(p.Properties) > 0 {
			walk(key, p.Properties, out)
		}
	}
}

func settings(s schemaFile) map[string]schemaNode {
	out := map[string]schemaNode{}
	for name, d := range s.Defs {
		walk(name, d.Properties, out)
	}
	return out
}

func toString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func TestLabelsCoverSchema(t *testing.T) {
	s, l := loadSchema(t), loadLabels(t)
	all := settings(s)
	for key, p := range all {
		if l.Labels[key] == "" {
			t.Errorf("labels.json has no label for %s", key)
		}
		// A choice from a fixed list, or boxes for a list of them, needs a word for every value.
		values := append([]any{}, p.Enum...)
		if p.Items != nil && p.Items.Ref == "" {
			values = append(values, p.Items.Enum...)
		}
		for _, v := range values {
			if v == nil {
				continue
			}
			if l.Values[key][toString(v)] == "" {
				t.Errorf("labels.json has no word for %s = %q", key, toString(v))
			}
		}
	}
	for key := range l.Labels {
		if _, ok := all[key]; !ok {
			t.Errorf("labels.json labels %s, which the schema does not have (or has as deprecated)", key)
		}
	}
}

// conditions are the settings of the built-in filter that are conditions, not how conditions behave.
func conditions(s schemaFile) []string {
	skip := map[string]bool{"Invert": true, "InvertResult": true, "FilterOnFailure": true}
	var out []string
	for name, p := range s.Defs["BuiltinFilter"].Properties {
		if !p.Deprecated && !skip[name] {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func TestBuiltinConditionsHaveTemplates(t *testing.T) {
	s, l := loadSchema(t), loadLabels(t)
	names := conditions(s)
	known := map[string]bool{}
	for _, name := range names {
		known[name] = true
		if l.Summary[name] == "" {
			t.Errorf("labels.json has no summary template for the condition %s", name)
		}
		if l.Reasons[name] == "" {
			t.Errorf("labels.json has no reasons template for the condition %s", name)
		}
		if s.Defs["BuiltinFilter"].Properties[name].Type == "boolean" && l.Summary[name+":off"] == "" {
			t.Errorf("labels.json has no summary for %s when it is off", name)
		}
	}
	// The program runs a function per condition: none is left without words.
	for name := range filters.BuiltinFilterFunctions {
		if l.Reasons[name] == "" {
			t.Errorf("the program runs the condition %s, and labels.json has no reasons template for it", name)
		}
	}
	for key := range l.Summary {
		bare := strings.TrimSuffix(key, ":off")
		if strings.Contains(bare, ".") || bare == "Redact" {
			continue
		}
		if !known[bare] {
			t.Errorf("labels.json has a summary for %s, which is not a condition", key)
		}
	}
	for key := range l.Reasons {
		if !known[key] {
			t.Errorf("labels.json has reasons for %s, which is not a condition", key)
		}
	}
}

func TestEveryModuleHasWordsAndASummary(t *testing.T) {
	s, l := loadSchema(t), loadLabels(t)
	for kind, p := range s.Defs["ProcessingStep"].Properties {
		mods := s.Defs[strings.TrimPrefix(p.Ref, "#/$defs/")].Modules
		if len(mods) == 0 {
			// Redact: options only.
			if l.Modules[kind].Label == "" || l.Summary[kind] == "" {
				t.Errorf("labels.json lacks words for %s", kind)
			}
			continue
		}
		for _, m := range mods {
			key := kind + "." + m
			if l.Modules[key].Label == "" || l.Modules[key].About == "" {
				t.Errorf("labels.json lacks a label or an about for the module %s", key)
			}
			if l.Summary[key] == "" && key != "Filter.Builtin" {
				t.Errorf("labels.json lacks a summary template for the module %s", key)
			}
		}
	}
}

// The OpenClaw note is the program's own sentence, word for word.
func TestOpenClawNoteIsTheProgramsWarning(t *testing.T) {
	l := loadLabels(t)
	for _, def := range []string{"LLMFilter", "LLMAnnotator"} {
		note, ok := l.ValueNotes[def+".Provider"]["openclaw"]
		if !ok || note.Text != core.OpenClawWarning {
			t.Errorf("%s.Provider: the note is %q, want core.OpenClawWarning", def, note.Text)
		}
	}
}

// The page matches a Model with the pattern from labels.json; the program matches it in Go. Both must agree, on
// every spelling, in every case.
func TestOpenClawModelPatternAgreesWithTheProgram(t *testing.T) {
	l := loadLabels(t)
	for _, def := range []string{"LLMFilter", "LLMAnnotator"} {
		var pattern string
		for k, n := range l.ValueNotes[def+".Model"] {
			if strings.HasPrefix(k, "^") {
				pattern = k
				if n.When["Provider"] != "unset" {
					t.Errorf("%s.Model: the note must apply only while Provider is unset", def)
				}
			}
		}
		if pattern == "" {
			t.Fatalf("%s.Model has no pattern", def)
		}
		// Go reads (?i) at the start; the page strips it and ignores case instead.
		re := regexp.MustCompile(strings.Replace(pattern, "^(?i)", "(?i)^", 1))
		for _, model := range []string{
			"openclaw", "openclaw/x", "openclaw:x", "agent:x", "OPENCLAW", "OpenClaw/Main", "Agent:Main", " openclaw ", "agent:",
			"openclawx", "my-openclaw", "agentx", "gpt-x", "", "llama3", "openclaw-x",
		} {
			want := core.LLMEndpoint{Model: model}.EndpointWarning() != ""
			if got := re.MatchString(strings.TrimSpace(model)); got != want {
				t.Errorf("%s.Model %q: the pattern says %v, the program says %v", def, model, got, want)
			}
		}
		// With a Provider set, the program does not warn about the model name.
		if warn := (core.LLMEndpoint{Provider: "openai", Model: "openclaw"}).EndpointWarning(); warn != "" {
			t.Errorf("the program warns about a model name with a Provider set; the note's when-condition no longer matches")
		}
	}
}
