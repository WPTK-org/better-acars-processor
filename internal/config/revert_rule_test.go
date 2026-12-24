package config_test

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"gopkg.in/yaml.v3"
)

// outside is the text above the step at index and the text below it. The comments right
// above a step at its column are of it, and all that is further in than its dash.
func outside(t *testing.T, text string, index int) (above, below string) {
	t.Helper()
	var read struct {
		Steps yaml.Node `yaml:"Steps"`
	}
	if err := yaml.Unmarshal([]byte(strings.ReplaceAll(text, "\r\n", "\n")), &read); err != nil {
		t.Fatal(err)
	}
	lines := linesOf(text)
	column := func(at int) int { return len(lines[at]) - len(strings.TrimLeft(lines[at], " ")) }
	comment := func(at int) bool { return strings.HasPrefix(strings.TrimSpace(lines[at]), "#") }
	dash := read.Steps.Content[index].Line - 1
	for !strings.HasPrefix(strings.TrimSpace(lines[dash]), "-") {
		dash--
	}
	start, end := dash, dash+1
	for start > 0 && comment(start-1) && column(start-1) == column(dash) {
		start--
	}
	for at := end; at < len(lines) && (strings.TrimSpace(lines[at]) == "" || comment(at) || column(at) > column(dash)); at++ {
		if strings.TrimSpace(lines[at]) != "" && column(at) > column(dash) {
			end = at + 1
		}
	}
	return strings.Join(lines[:start], ""), strings.Join(lines[end:], "")
}

// firstDifference is the lines around the first one that is not in both.
func firstDifference(got, want string) string {
	a, b := linesOf(got), linesOf(want)
	at := 0
	for at < min(len(a), len(b)) && a[at] == b[at] {
		at++
	}
	near := func(lines []string) string {
		var near strings.Builder
		for _, line := range lines[max(min(at, len(lines))-5, 0):min(at+12, len(lines))] {
			// An end that is not a \n is not seen otherwise.
			fmt.Fprintf(&near, "%s\n", strings.Trim(strconv.Quote(strings.TrimSuffix(line, "\n")), `"`))
		}
		return near.String()
	}
	return fmt.Sprintf("line %d, got\n%s\nnot\n%s", at+1, near(a), near(b))
}

// draftFile is a draft while it is edited.
type draftFile struct {
	t       *testing.T
	running string
	dir     string
	last    *config.Edit
}

func (d *draftFile) text() string {
	if d.last.Data == nil {
		return d.running
	}
	return string(d.last.Data)
}

// with is the draft after a request with ops, leaving out those this config does not take.
func (d *draftFile) with(ops ...config.Op) *draftFile {
	d.t.Helper()
	ops = slices.Clone(ops)
	for {
		got, err := config.ApplyOpsConfirmed([]byte(d.running), d.last.Data, d.last.Table, ops, d.dir, true)
		var problem *config.OpError
		if errors.As(err, &problem) && problem.Index < len(ops) {
			ops = slices.Delete(ops, problem.Index, problem.Index+1)
			continue
		}
		if err != nil {
			d.t.Fatalf("%+v: %v", ops, err)
		}
		return &draftFile{d.t, d.running, d.dir, got}
	}
}

// editsOfStep are the edits that change nothing but the step at index of the draft: one
// request for each name.
func editsOfStep(d *draftFile, index int) map[string][]config.Op {
	view := config.View([]byte(d.text()), d.dir)
	steps := view.File.(map[string]any)["Steps"].([]any)
	edits := map[string][]config.Op{}
	add := func(name string, op config.Op) { edits[name] = append(edits[name], op) }
	at := func(path ...any) []any { return append([]any{"Steps", index}, path...) }
	zero := 0
	var walk func(v any, path []any)
	walk = func(v any, path []any) {
		path = slices.Clone(path)
		switch v := v.(type) {
		case bool:
			add("set", config.Op{Op: "set", Path: path, Value: !v})
			edits["unset a setting"] = []config.Op{{Op: "unset", Path: path}}
		case []any:
			if len(v) == 0 {
				return
			}
			if _, isText := v[0].(string); isText {
				add("a whole list", config.Op{Op: "set", Path: path, Value: append(slices.Clone(v), "ZZ")})
				add("add an item", config.Op{Op: "insertItem", Path: path, Index: &zero, Value: "ZZ"})
			}
			last := len(v) - 1
			add("move an item", config.Op{Op: "moveItem", Path: path, From: &zero, To: &last})
			add("remove an item", config.Op{Op: "deleteItem", Path: path, Index: &last})
		case map[string]any:
			for _, key := range slices.Sorted(maps.Keys(v)) {
				walk(v[key], append(path, key))
			}
			if len(path) > 2 {
				add("unset everything", config.Op{Op: "unset", Path: path})
			}
		}
	}
	walk(steps[index], at())
	for _, set := range []struct {
		path  []any
		value any
	}{
		{at("Filter", "Builtin", "Emergency"), true},
		{at("Filter", "Builtin", "Labels"), []any{"SA"}},
		{at("Annotate", "Tar1090", "SelectedFields"), []any{"ZZ"}},
		{at("Send", "Webhook", "Method"), "PUT"},
		{at("Send", "Discord", "Embed"), true},
	} {
		add("add", config.Op{Op: "set", Path: set.path, Value: set.value})
		edits[fmt.Sprint("add ", set.path[2:])] = []config.Op{{Op: "set", Path: set.path, Value: set.value}}
	}
	shown := view.Steps[index]
	box := func(name, text string) {
		if len(text) <= config.MaxStepYAML {
			add(name, config.Op{Op: "setStepYAML", Index: &index, YAML: text})
		}
	}
	box("YAML with less", "Filter:\n  Builtin:\n    HasText: false\n")
	if !strings.Contains(shown, "Annotate:") {
		box("YAML with more", shown+"# the last\nAnnotate:\n  Label:\n    Enabled: true\n  # after it\n")
	}
	var bare []string
	for l := range strings.Lines(shown) {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			bare = append(bare, l)
		}
	}
	box("YAML with no comments", strings.Join(bare, ""))
	return edits
}

// revertible are configs where a comment stands where an edit could take it for another's.
var revertible = map[string]string{
	"switched off under it": `Steps:
  - Annotate:
      ACARS:
        Enabled: true
  - Filter:
      Builtin:
        HasText: true
        # Emergency: true
`,
	"further out": `Steps:
  - Filter:
      Builtin:
        HasText: true
  # - Send:
  #     Discord: x

# My notes
`,
	"no empty line": `Steps:
  - Filter:
      Builtin:
        HasText: true
  # - Send:
# My notes
ACARSProcessorSettings:
  LogLevel: info
`,
	"under a list": `Steps:
  - Filter:
      Builtin:
        Labels:
          - H1
        # HasText: true

  # - Send: {}
  - Send:
      Webhook:
        Method: PUT
`,
	"right under it": `Steps:
  - Filter:
      Builtin:
        HasText: true
        # Labels: [H1]
  - Send:
      Webhook:
        Method: PUT
# end
`,
	"first column": `Steps:
- Filter:
    Builtin:
      HasText: true
#     Emergency: true
      Labels: [H1]
#     - SA
# - Annotate: {}


- Send:
    Webhook:
      Method: PUT # put
#   Discord:
      URL: https://hooks.invalid/a

# end

ACARSProcessorSettings:
  LogLevel: info
`,
	"the same again": `Steps:
  # same

  # same
  - Filter:
      Builtin:
        HasText: true
        # same
  # same
        FromAircraft: true
  # same

  # same
  - Send:
      Webhook:
        # same
        Method: PUT
  # same
`,
	"uneven": `Steps:

  # one

  # two
  - Filter: {Builtin: {HasText: true}}   # flow


  - Filter:
        Builtin:
            Labels:   # three
            -   H1
            - "Q0"


            HasText:   true

  -   Annotate:
        Label:
          Enabled: yes
  - # four
    Send:
      Webhook:
        Method: "PUT"



`,
	"line ends of the library": "# one\u2028\nSteps:\r  # two\u0085  - Filter:\n      LLM:\n        UserPrompt: \"a\u2028          b\u2029          \"\u2028" +
		"      # three\u2029\n\n  # four\u2028\u2028  - Filter: {Builtin: {Labels: ['H1']}}\r\r  # five\n  # six\u0085\n  - Send:\n" +
		"      Discord:\n        MessageGoTemplate: |\n          a\u2028          # b\u2029\u2029          c\n        # seven\u0085        Embed: true\u2029# eight",
	"line ends of an old Mac": "Steps:\r  # one\r  - Filter: {Builtin: {Labels: ['H1']}}\r\r  # two\r\r  - Filter:\r      Builtin:\r        Emergency: true\r",
}

// Whatever was done to a step, revertStep gives back the text as it was, and an edit of a
// step leaves every line outside it as it was. That holds with other changes in the draft.
// Only the texts made for this are tried with everything, as every edit takes its time.
func TestRevertStepGivesTheTextBack(t *testing.T) {
	t.Parallel()
	texts := ruleTexts(t)
	// It is examples/config_example.yaml of an older version.
	delete(texts, "testdata/upstream-v2.0.3-config.yaml")
	// The shorter ones in revertible have every line end too.
	delete(texts, "awkward, every line end")
	maps.Copy(texts, revertible)
	for name, text := range fewWithRace(t, texts, "awkward", "under a list") {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			running, example := &draftFile{t, text, t.TempDir(), &config.Edit{}}, strings.HasSuffix(name, ".yaml")
			count := len(config.View([]byte(text), running.dir).Steps)
			back := func(kind string, base, edited *draftFile, id string) {
				t.Helper()
				got := edited.with(config.Op{Op: "revertStep", ID: id})
				if got.text() != base.text() {
					t.Fatalf("%s, then revertStep %s: %s\nfrom\n%s", kind, id, firstDifference(got.text(), base.text()), edited.text())
				}
				if base == running && !got.last.SameAsRunning {
					t.Fatalf("%s, then revertStep %s: not the running config", kind, id)
				}
			}
			for index := range count {
				id := fmt.Sprint("s", index+1)
				bases := map[string]*draftFile{"": running}
				if !example {
					other := running.with(config.Op{Op: "set", Path: []any{"ACARSProcessorSettings", "LogLevel"}, Value: "debug"})
					if count > 1 {
						next := (index + 1) % count
						other = other.with(editsOfStep(other, next)["add"]...).with(editsOfStep(other, next)["set"]...)
					}
					bases[" with another change"] = other
				}
				for what, base := range bases {
					above, below := outside(t, base.text(), index)
					for kind, ops := range editsOfStep(base, index) {
						if example && strings.HasPrefix(kind, "add [") {
							continue
						}
						kind = fmt.Sprintf("step %d%s, %s", index+1, what, kind)
						edited := base.with(ops...)
						if got := edited.text(); !strings.HasPrefix(got, above) || !strings.HasSuffix(got, below) {
							t.Fatalf("%s: %s", kind, firstDifference(got, base.text()))
						}
						back(kind, base, edited, id)
					}
					back("delete"+what, base, base.with(config.Op{Op: "deleteStep", Index: &index}), id)
					for to := range count {
						if to != index {
							back(fmt.Sprintf("move to %d%s", to, what), base, base.with(config.Op{Op: "moveStep", From: &index, To: &to}), id)
						}
					}
				}
			}
			insert := func(d *draftFile, at int) *draftFile {
				return d.with(config.Op{Op: "insertStep", Index: &at, Step: map[string]any{"Filter": map[string]any{"Builtin": map[string]any{"HasText": true}}}})
			}
			for at := range count + 1 {
				back(fmt.Sprint("insert at ", at), running, insert(running, at), "n1")
			}
			// All of the steps, one after the other, put back in the same order and the other way.
			last := count - 1
			for kind, edited := range map[string]func(d *draftFile, index int) *draftFile{
				"delete": func(d *draftFile, index int) *draftFile {
					return d.with(config.Op{Op: "deleteStep", Index: new(int)})
				},
				"move": func(d *draftFile, index int) *draftFile {
					return d.with(config.Op{Op: "moveStep", From: &index, To: new(int)})
				},
				"unset": func(d *draftFile, index int) *draftFile { return d.with(editsOfStep(d, index)["unset everything"]...) },
				"YAML":  func(d *draftFile, index int) *draftFile { return d.with(editsOfStep(d, index)["YAML with less"]...) },
				"another in place of": func(d *draftFile, index int) *draftFile {
					if d = d.with(config.Op{Op: "deleteStep", Index: new(int)}); index == last {
						d = insert(d, 0)
					}
					return d
				},
				"the last to the front, then delete": func(d *draftFile, index int) *draftFile {
					switch index {
					case 0:
						return d.with(config.Op{Op: "moveStep", From: &last, To: new(int)})
					case 1:
						return d.with(config.Op{Op: "deleteStep", Index: &last})
					}
					return d
				},
			} {
				changed := running
				for index := range count {
					changed = edited(changed, index)
				}
				var ids []string
				for index := range count {
					ids = append(ids, fmt.Sprint("s", index+1))
				}
				for _, step := range changed.last.Table.Steps {
					if strings.HasPrefix(step.ID, "n") {
						ids = append(ids, step.ID)
					}
				}
				for range 2 {
					slices.Reverse(ids)
					d, log := changed, []string{changed.text()}
					for _, id := range ids {
						if d = d.with(config.Op{Op: "revertStep", ID: id}); d.last.SameAsRunning {
							break
						}
						log = append(log, d.text())
					}
					if d.text() != text || !d.last.SameAsRunning {
						t.Fatalf("%s all, then put back %v: %s\nafter\n%s", kind, ids, firstDifference(d.text(), text), strings.Join(log, "\n-----\n"))
					}
				}
			}
		})
	}
}
