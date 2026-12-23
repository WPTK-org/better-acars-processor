package web

import (
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"
)

// These tests hold the Settings page to the schema: every setting a person can change that is not a step sits in one
// group of labels.json, and the owner's settings carry the words he asked for.

type settingNode struct {
	Type        string                 `json:"type"`
	Description string                 `json:"description"`
	Default     any                    `json:"default"`
	Enum        []any                  `json:"enum"`
	Properties  map[string]settingNode `json:"properties"`
	Ref         string                 `json:"$ref"`
	Deprecated  bool                   `json:"x-deprecated"`
	Modules     []string               `json:"x-modules"`
}

type settingSchema struct {
	Defs map[string]settingNode `json:"$defs"`
}

type settingGroup struct {
	ID    string   `json:"id"`
	Title string   `json:"title"`
	Paths []string `json:"paths"`
}

type settingRule struct {
	ID    string   `json:"id"`
	Group string   `json:"group"`
	Off   []string `json:"off"`
	Path  string   `json:"path"`
	Why   string   `json:"why"`
}

type settingWords struct {
	Groups struct {
		Settings []settingGroup `json:"settings"`
	} `json:"groups"`
	Warnings map[string]string `json:"warnings"`
	Settings struct {
		Why      map[string]string `json:"why"`
		Rules    []settingRule     `json:"rules"`
		NoneWord map[string]string `json:"noneWord"`
	} `json:"settings"`
}

func loadSettingSchema(t *testing.T) settingSchema {
	t.Helper()
	data, err := os.ReadFile("../schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var s settingSchema
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func loadSettingWords(t *testing.T) settingWords {
	t.Helper()
	var w settingWords
	if err := json.Unmarshal([]byte(read(t, "assets/labels.json")), &w); err != nil {
		t.Fatal(err)
	}
	return w
}

// settingLeaf is a setting with the name of the definition that holds it, which is what the words of a setting hang on
// (the JS side reads them as <definition>.<key>).
type settingLeaf struct {
	settingNode
	Parent string
}

// settingLeaves lists the dotted path of every setting under the program settings and the digest. A leaf is a plain
// value, a list, or an object made of modules (the digest's receivers). Deprecated names are left out.
func settingLeaves(s settingSchema) map[string]settingLeaf {
	out := map[string]settingLeaf{}
	var walk func(path, parent string, n settingNode)
	walk = func(path, parent string, n settingNode) {
		d, name := n, parent
		if n.Ref != "" {
			name = strings.TrimPrefix(n.Ref, "#/$defs/")
			d = s.Defs[name]
		}
		if len(d.Properties) == 0 || len(d.Modules) > 0 {
			out[path] = settingLeaf{n, parent}
			return
		}
		for key, p := range d.Properties {
			if !p.Deprecated {
				walk(path+"."+key, name, p)
			}
		}
	}
	for _, root := range []string{"ACARSProcessorSettings", "Digest"} {
		walk(root, "Config", s.Defs["Config"].Properties[root])
	}
	return out
}

func TestSettingsGroupsCoverDigestAndRecording(t *testing.T) {
	s, w := loadSettingSchema(t), loadSettingWords(t)
	leaves := settingLeaves(s)
	// The ones the owner named, and the blocks the schema has now: they must be among the leaves, so a rename in the
	// schema cannot make this test pass by finding nothing.
	for _, must := range []string{
		"Digest.Schedule", "Digest.Time", "Digest.Weekday", "Digest.Send",
		"ACARSProcessorSettings.Recording.KeepMegabytes",
		"ACARSProcessorSettings.HideOwnerNamesFromPublic",
		"ACARSProcessorSettings.HTTPServer.Tracks",
		"ACARSProcessorSettings.Database.Enabled", "ACARSProcessorSettings.Database.ConnectionString",
		"ACARSProcessorSettings.LLM.DailyRequestLimit", "ACARSProcessorSettings.LLM.LogPrompts",
		"ACARSProcessorSettings.Timezone", "ACARSProcessorSettings.ACARSHub.Additional",
		"ACARSProcessorSettings.ACARSHub.Intake.KeepXID",
	} {
		if _, ok := leaves[must]; !ok {
			t.Errorf("the schema has no setting %s", must)
		}
	}
	count := map[string]int{}
	ids := map[string]bool{}
	for _, g := range w.Groups.Settings {
		if g.ID == "" || g.Title == "" || ids[g.ID] {
			t.Errorf("group %q has no id or title, or its id is used twice", g.ID)
		}
		ids[g.ID] = true
		for _, p := range g.Paths {
			count[p]++
		}
	}
	var names []string
	for p := range leaves {
		names = append(names, p)
	}
	sort.Strings(names)
	for _, p := range names {
		if count[p] != 1 {
			t.Errorf("the setting %s is in %d groups of labels.json, want exactly 1", p, count[p])
		}
	}
	for p := range count {
		if _, ok := leaves[p]; !ok {
			t.Errorf("a group of labels.json holds %s, which is not a setting of the schema (or is deprecated)", p)
		}
	}
	// What is off, and why: every rule names real settings and real groups.
	for _, r := range w.Settings.Rules {
		if r.Why == "" {
			t.Errorf("the rule %s has no reason", r.ID)
		}
		for _, p := range append([]string{r.Path}, r.Off...) {
			if _, ok := leaves[p]; !ok {
				t.Errorf("the rule %s names %s, which is not a setting", r.ID, p)
			}
		}
		if r.Group != "" && !ids[r.Group] {
			t.Errorf("the rule %s names the group %s, which does not exist", r.ID, r.Group)
		}
	}
	// A fixed list with no default of its own needs a word for "none", or the page could not put it back.
	// The word hangs on <definition>.<key>, exactly as the page reads it, not on any name that ends in the key.
	for p, n := range leaves {
		def := n.settingNode
		if n.Ref != "" {
			def = s.Defs[strings.TrimPrefix(n.Ref, "#/$defs/")]
		}
		if len(def.Enum) > 0 && def.Default == nil {
			key := p[strings.LastIndex(p, ".")+1:]
			if w.Settings.NoneWord[n.Parent+"."+key] == "" {
				t.Errorf("%s is a choice with no default, and labels.json has no word for none under %s.%s", p, n.Parent, key)
			}
		}
	}
}

// The owner's rules for three settings, in the words of the page.
func TestOwnerSettingTexts(t *testing.T) {
	s, w := loadSettingSchema(t), loadSettingWords(t)
	leaves := settingLeaves(s)

	// Hiding owner names is an on or off setting, explained with the schema's own description.
	hide := leaves["ACARSProcessorSettings.HideOwnerNamesFromPublic"].settingNode
	if hide.Type != "boolean" {
		t.Errorf("HideOwnerNamesFromPublic is %q, want a boolean", hide.Type)
	}
	if got := w.Settings.Why["ACARSProcessorSettings.HideOwnerNamesFromPublic"]; got == "" || got != hide.Description {
		t.Errorf("the explanation of hiding owner names is %q, want the schema's description %q", got, hide.Description)
	}

	// Keeping partial blocks warns that it affects filters.
	warn := w.Warnings["IntakeConfig.KeepPartialBlocks"]
	if warn == "" || !strings.Contains(strings.ToLower(warn), "filter") {
		t.Errorf("KeepPartialBlocks has the warning %q, want one that names filters", warn)
	}

	// Keeping CPDLC acknowledgements explains on and off, and recommends off.
	why := w.Settings.Why["IntakeConfig.KeepCPDLCAcknowledgments"]
	for _, want := range []string{"turn it on", "off is recommended", "dropped"} {
		if !strings.Contains(strings.ToLower(why), want) {
			t.Errorf("the explanation of CPDLC acknowledgements lacks %q: %q", want, why)
		}
	}

	// Recording says it holds the message text as received.
	if rec := w.Warnings["RecordingSettings.KeepMegabytes"]; !strings.Contains(rec, "nothing taken out") {
		t.Errorf("recording has the warning %q, want one that says the text is not redacted", rec)
	}

	// No sentence of the page names an option of the config: a name with a second capital and six letters. Every owner text
	// is scanned as written (a capital is what gives a name away), not a lowercased copy.
	for key, text := range map[string]string{
		"hide why": w.Settings.Why["ACARSProcessorSettings.HideOwnerNamesFromPublic"], "CPDLC why": why, "partial blocks warning": warn, "recording warning": w.Warnings["RecordingSettings.KeepMegabytes"],
	} {
		for _, word := range strings.Fields(text) {
			word = strings.Trim(word, ".,:;()")
			if len(word) >= 6 && strings.ToUpper(word[:1]) == word[:1] && strings.ContainsAny(word[1:], "ABCDEFGHIJKLMNOPQRSTUVWXYZ") && !strings.EqualFold(word, "WILCO") && !strings.EqualFold(word, "ROGER") {
				t.Errorf("the %s text holds %q, which reads like an option name", key, word)
			}
		}
	}
}
