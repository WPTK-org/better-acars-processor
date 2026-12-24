package web

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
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
	Short string `json:"short"`
}

type dependsOn struct {
	Key string `json:"key"`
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
	Hide       map[string][]string             `json:"hide"`
	Order      map[string][]string             `json:"order"`
	Last       []string                        `json:"last"`
	DependsOn  map[string]dependsOn            `json:"dependsOn"`
	Warnings   map[string]string               `json:"warnings"`
	Nouns      map[string]string               `json:"nouns"`
	MapLabels  map[string][]string             `json:"mapLabels"`
	Aliases    map[string]map[string]string    `json:"aliases"`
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

// moduleDef is the definition a module of the step list is made of: "Send.Webhook", or "Redact" (its options sit in the step).
func moduleDef(s schemaFile, key string) (schemaNode, bool) {
	kind, module, found := strings.Cut(key, ".")
	prop, ok := s.Defs["ProcessingStep"].Properties[kind]
	if !ok {
		return schemaNode{}, false
	}
	kd := s.Defs[strings.TrimPrefix(prop.Ref, "#/$defs/")]
	if !found {
		return kd, true
	}
	mp, ok := kd.Properties[module]
	if !ok {
		return schemaNode{}, false
	}
	return s.Defs[strings.TrimPrefix(mp.Ref, "#/$defs/")], true
}

// The tables of labels.json that are keyed by a setting or a module name a setting or a module that exists, so a rename
// in the schema is a failing test and not a page that quietly loses its words.
func TestLabelTablesNameWhatTheSchemaHas(t *testing.T) {
	s, l := loadSchema(t), loadLabels(t)
	all := settings(s)
	for name, table := range map[string][]string{"warnings": keys(l.Warnings), "nouns": keys(l.Nouns), "mapLabels": keys(l.MapLabels), "valueNotes": keys(l.ValueNotes), "aliases": keys(l.Aliases), "dependsOn": keys(l.DependsOn)} {
		for _, key := range table {
			if _, ok := all[key]; !ok {
				t.Errorf("labels.json %s names %s, which the schema does not have", name, key)
			}
		}
	}
	for table, byModule := range map[string]map[string][]string{"hide": l.Hide, "order": l.Order} {
		for key, props := range byModule {
			def, ok := moduleDef(s, key)
			if !ok {
				t.Errorf("labels.json %s names the module %s, which the schema does not have", table, key)
				continue
			}
			for _, p := range props {
				if _, ok := def.Properties[p]; !ok {
					t.Errorf("labels.json %s of %s names %s, which the module does not have", table, key, p)
				}
			}
		}
	}
	// "last" is for the Send modules: a name must belong to at least one of them.
	for _, name := range l.Last {
		found := false
		for _, m := range s.Defs["ReceiverStep"].Modules {
			if def, ok := moduleDef(s, "Send."+m); ok {
				if _, has := def.Properties[name]; has {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("labels.json last names %s, which no Send module has", name)
		}
	}
	// A dependency is on a setting of the same definition, and every receiver with the unredacted switch has one.
	for key, dep := range l.DependsOn {
		def, _, _ := strings.Cut(key, ".")
		if _, ok := s.Defs[def].Properties[dep.Key]; !ok {
			t.Errorf("labels.json dependsOn %s depends on %s, which %s does not have", key, dep.Key, def)
		}
	}
	for name, d := range s.Defs {
		if _, ok := d.Properties["AllowUnredactedPublic"]; ok && l.DependsOn[name+".AllowUnredactedPublic"].Key == "" {
			t.Errorf("labels.json dependsOn has nothing for %s.AllowUnredactedPublic", name)
		}
	}
}

// The schema has no list for two settings of the Builtin filter, so the form's choices are compared with those the
// program names when it refuses another one.
func TestFilterChoicesAreTheProgramsOwn(t *testing.T) {
	l := loadLabels(t)
	for name, f := range map[string]filters.BuiltinFilter{
		"Kinds":           {Kinds: []string{"made up"}},
		"EmergencyStatus": {EmergencyStatus: []string{"made up"}},
	} {
		problems := errors.Join(f.Info().Problems...)
		if problems == nil {
			t.Errorf("%s takes anything", name)
			continue
		}
		_, list, _ := strings.Cut(problems.Error(), " is not one of ")
		want := strings.Split(list, ", ")
		sort.Strings(want)
		if got := keys(l.Values["BuiltinFilter."+name]); !slices.Equal(got, want) {
			t.Errorf("labels.json offers %q for %s, the program takes %q", got, name, want)
		}
	}
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var placeholder = regexp.MustCompile(`\{(\w+)\}`)

// A summary names the module's own settings, and every module has a short name for the trace.
func TestSummaryPlaceholdersAndShortNames(t *testing.T) {
	s, l := loadSchema(t), loadLabels(t)
	for key, tpl := range l.Summary {
		if !strings.Contains(key, ".") && key != "Redact" {
			continue // a condition: its one placeholder is {value}
		}
		def, ok := moduleDef(s, key)
		if !ok {
			t.Errorf("labels.json has a summary for %s, which is not a module", key)
			continue
		}
		for _, m := range placeholder.FindAllStringSubmatch(tpl, -1) {
			if _, ok := def.Properties[m[1]]; !ok {
				t.Errorf("the summary of %s uses {%s}, which the module does not have", key, m[1])
			}
		}
	}
	for key, w := range l.Modules {
		if _, ok := moduleDef(s, key); !ok {
			t.Errorf("labels.json has words for %s, which is not a module", key)
		}
		if w.Short == "" && key != "Redact" {
			t.Errorf("labels.json has no short name for the module %s", key)
		}
	}
}
