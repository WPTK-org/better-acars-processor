package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// An op that fails part of the way leaves the tree whole: a copy that cannot be
// made is not put in the place of an alias, and an anchor that is still used is
// not taken away.
func TestFailedCopyLeavesTheTreeWhole(t *testing.T) {
	const text = "Steps:\n  - &a {Filter: {Builtin: {StationID: A}}}\n  - *a\n"
	load := func(t *testing.T) *editor {
		t.Helper()
		doc, err := parseForEdit([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return &editor{doc: doc, budget: 0}
	}
	t.Run("freeAnchor", func(t *testing.T) {
		e := load(t)
		anchor := stepsOf(e.doc.Content[0])[0]
		if err := e.freeAnchor(anchor); err == nil {
			t.Fatal("no error without a budget")
		}
		steps := stepsOf(e.doc.Content[0])
		if steps[1] == nil || steps[1].Kind != yaml.AliasNode || steps[1].Alias != anchor || anchor.Anchor != "a" {
			t.Errorf("the alias or the anchor was changed: %+v %+v", steps[1], anchor)
		}
		out, err := marshalDoc(e.doc, false)
		if err != nil || !strings.Contains(string(out), "*a") {
			t.Errorf("%v: %s", err, out)
		}
	})
	t.Run("fixAliasOrder", func(t *testing.T) {
		e := load(t)
		list := stepsOf(e.doc.Content[0])
		// The alias comes before its anchor, as it does after a move.
		seq := e.doc.Content[0].Content[1]
		seq.Content[0], seq.Content[1] = list[1], list[0]
		if err := e.fixAliasOrder(); err == nil {
			t.Fatal("no error without a budget")
		}
		if seq.Content[0] == nil || seq.Content[0].Kind != yaml.AliasNode {
			t.Errorf("the alias was replaced by %+v", seq.Content[0])
		}
	})
}

// Taking away what is not there changes nothing of the tree, whatever is on the
// way to it: an alias is not copied, an anchor is not freed, a merge is not
// written out.
func TestUnsetOfNothingLeavesTheTreeAlone(t *testing.T) {
	const text = "Base: &base {Embed: true}\nSteps:\n  - &s {Send: {Discord: {<<: *base, URL: http://d.invalid/}}}\n  - *s\n"
	doc, err := parseForEdit([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	before, err := marshalDoc(doc, false)
	if err != nil {
		t.Fatal(err)
	}
	e := &editor{doc: doc, budget: treeBudget, table: NewStepTable(2, nil), run: doc.Content[0]}
	for _, path := range [][]any{
		{"Steps", 1, "Send", "Discord", "TimestampStyle"},
		{"Steps", 1, "Send", "Webhook", "URL"},
		{"Steps", 0, "Send", "Discord", "TimestampStyle"},
		{"Steps", 5, "Send"},
	} {
		if err := e.unset(Op{Op: "unset", Path: path}); err != nil {
			t.Fatalf("%v: %v", path, err)
		}
	}
	after, err := marshalDoc(doc, false)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) || !strings.Contains(string(after), "*s") || !strings.Contains(string(after), "<<: *base") {
		t.Errorf("the tree was changed:\n%s\n%s", before, after)
	}
	// What is there is still taken away, wherever it comes from.
	if err := e.unset(Op{Op: "unset", Path: []any{"Steps", 1, "Send", "Discord", "Embed"}}); err != nil {
		t.Fatal(err)
	}
	if out, _ := marshalDoc(doc, false); strings.Count(string(out), "Embed") != 1 {
		t.Errorf("the merged setting was not taken away from that step only:\n%s", out)
	}
}

// An emptied container inside an item of a list that is not the steps is looked
// for in the running config by the item's place, which is not its place once an
// item was inserted before it: after an insertItem earlier in the same list the
// container the running file holds empty was taken away. Pruning stops at such an
// item instead.
func TestPruneEmptyStopsAtAnItemThatIsNoStep(t *testing.T) {
	const running = "ACARSProcessorSettings:\n  Additional:\n    - Tag: A\n      Extra: {}\n"
	const draft = "ACARSProcessorSettings:\n  Additional:\n    - Tag: new\n    - Tag: A\n      Extra: {}\n"
	load := func(text string) *yaml.Node {
		doc, err := parseForEdit([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	e := &editor{doc: load(draft), runDoc: load(running), run: load(running).Content[0], table: NewStepTable(0, nil)}
	e.pruneEmpty([]any{"ACARSProcessorSettings", "Additional", 1, "Extra"})
	out, err := marshalDoc(e.doc, false)
	if err != nil || !strings.Contains(string(out), "Extra: {}") {
		t.Errorf("the container the running file holds empty was taken away (%v):\n%s", err, out)
	}
	// What is not inside such an item is pruned as before.
	e = &editor{doc: load("ACARSProcessorSettings:\n  Database: {}\n"), runDoc: load("{}\n"), run: load("{}\n").Content[0], table: NewStepTable(0, nil)}
	e.pruneEmpty([]any{"ACARSProcessorSettings", "Database"})
	if out, _ := marshalDoc(e.doc, false); strings.Contains(string(out), "Database") || strings.Contains(string(out), "ACARSProcessorSettings") {
		t.Errorf("an emptied container the running file has none of was kept:\n%s", out)
	}
}

// The stop is by design, and pinned: an emptied container inside an item of a
// list that is no step is left in the draft even where the running config has
// nothing like it, because the item cannot be found there. The draft then holds
// an empty container, which is harmless and is dropped when the item goes.
func TestPruneEmptyLeavesAnEmptyContainerInsideAnItem(t *testing.T) {
	load := func(text string) *yaml.Node {
		doc, err := parseForEdit([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	e := &editor{
		doc:    load("ACARSProcessorSettings:\n  Additional:\n    - Tag: new\n      Extra: {}\n"),
		runDoc: load("{}\n"), run: load("{}\n").Content[0], table: NewStepTable(0, nil),
	}
	e.pruneEmpty([]any{"ACARSProcessorSettings", "Additional", 0, "Extra"})
	if out, err := marshalDoc(e.doc, false); err != nil || !strings.Contains(string(out), "Extra: {}") {
		t.Errorf("pruning went through an item that is no step (%v):\n%s", err, out)
	}
}
