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
	e := &editor{doc: doc, budget: treeBudget, table: NewStepTable(2), run: doc.Content[0]}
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
