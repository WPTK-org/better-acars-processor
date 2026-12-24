package config_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

const threeSteps = `Steps:
  - Filter:
      Builtin: {StationID: TEST-1}
  - Annotate:
      Tar1090: {URL: "http://tar.invalid/"}
  - Send:
      Webhook: {URL: "http://hook.invalid/"}
`

// states reads the steps of a draft as the page is told of them.
func states(e *config.Edit, running string) (out []string) {
	for _, v := range e.Table.Views(config.StepNodes([]byte(running)), config.StepNodes(e.Data)) {
		runningID := "-"
		if v.RunningID != nil {
			runningID = *v.RunningID
		}
		out = append(out, v.ID+"/"+runningID+"/"+v.State)
	}
	return out
}

func TestStepIDsAfterMoveDeleteInsert(t *testing.T) {
	// Step 2 above step 1: the draft's positions are s2, s1, s3.
	got := edit(t, threeSteps, "", nil, `[{"op":"moveStep","from":1,"to":0}]`)
	if want := []string{"s2/s2/moved", "s1/s1/same", "s3/s3/same"}; !slices.Equal(states(got, threeSteps), want) {
		t.Errorf("after the move %v, want %v", states(got, threeSteps), want)
	}
	// The ids follow the steps through more ops, and a new step is n1, then n2.
	got = edit(t, threeSteps, string(got.Data), got.Table, `[
	  {"op":"deleteStep","index":1},
	  {"op":"insertStep","index":0,"step":{"Filter":{"Builtin":{"StationID":"A"}}}},
	  {"op":"insertStep","index":3,"step":{"Filter":{"Builtin":{"StationID":"B"}}}},
	  {"op":"set","path":["Steps",1,"Annotate","Tar1090","URL"],"value":"http://other.invalid/"}
	]`)
	want := []string{"n1/-/added", "s2/s2/changed", "s3/s3/same", "n2/-/added"}
	if !slices.Equal(states(got, threeSteps), want) {
		t.Errorf("got %v, want %v", states(got, threeSteps), want)
	}
	if !slices.Equal(got.Table.Deleted, []string{"s1"}) {
		t.Errorf("deleted %v", got.Table.Deleted)
	}
	// An op that fails changes nothing, the ids included, however many ops that
	// were taken come before it: a step is moved, one is inserted (and takes an id),
	// one is deleted (and is listed as deleted), a value is set.
	table, data := got.Table.Clone(), string(got.Data)
	if _, err := config.ApplyOps([]byte(threeSteps), got.Data, got.Table, ops(t, `[
	  {"op":"moveStep","from":0,"to":2},
	  {"op":"insertStep","index":0,"step":{"Filter":{"Builtin":{"StationID":"C"}}}},
	  {"op":"deleteStep","index":1},
	  {"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"},
	  {"op":"deleteStep","index":99}]`), t.TempDir()); err == nil {
		t.Fatal("no error")
	}
	if !reflect.DeepEqual(table, got.Table) || string(got.Data) != data {
		t.Errorf("the table or the text changed: %+v", got.Table)
	}
	// A request that is then taken is as if the failed one had not been: the next new step is n3.
	again := edit(t, threeSteps, string(got.Data), got.Table, `[{"op":"insertStep","index":0,"step":{"Filter":{"Builtin":{"StationID":"D"}}}}]`)
	if ids := states(again, threeSteps); ids[0] != "n3/-/added" {
		t.Errorf("after a failed request the new step is %v", ids)
	}
}

func TestRevertStep(t *testing.T) {
	// A move is undone: s2 goes after the nearest earlier running step.
	moved := edit(t, threeSteps, "", nil, `[{"op":"moveStep","from":1,"to":0}]`)
	back := edit(t, threeSteps, string(moved.Data), moved.Table, `[{"op":"revertStep","id":"s2"}]`)
	if want := []string{"s1/s1/same", "s2/s2/same", "s3/s3/same"}; !slices.Equal(states(back, threeSteps), want) || !back.SameAsRunning {
		t.Errorf("after revertStep s2: %v, same as running: %v", states(back, threeSteps), back.SameAsRunning)
	}
	// A delete is undone, in its place.
	deleted := edit(t, threeSteps, "", nil, `[{"op":"deleteStep","index":1}]`)
	back = edit(t, threeSteps, string(deleted.Data), deleted.Table, `[{"op":"revertStep","id":"s2"}]`)
	if !back.SameAsRunning || len(back.Table.Deleted) != 0 || !slices.Equal(states(back, threeSteps), []string{"s1/s1/same", "s2/s2/same", "s3/s3/same"}) {
		t.Errorf("after undoing the delete: %v %v", states(back, threeSteps), back.Table.Deleted)
	}
	// A change is undone, and with it a step that moved and changed.
	changed := edit(t, threeSteps, "", nil, `[{"op":"set","path":["Steps",2,"Send","Webhook","URL"],"value":"http://x.invalid/"},{"op":"moveStep","from":2,"to":0}]`)
	back = edit(t, threeSteps, string(changed.Data), changed.Table, `[{"op":"revertStep","id":"s3"}]`)
	if !back.SameAsRunning {
		t.Errorf("after revertStep s3:\n%s", back.Data)
	}
	// An added step is removed.
	added := edit(t, threeSteps, "", nil, `[{"op":"insertStep","index":1,"step":{"Filter":{"Builtin":{"StationID":"A"}}}}]`)
	back = edit(t, threeSteps, string(added.Data), added.Table, `[{"op":"revertStep","id":"n1"}]`)
	if !back.SameAsRunning {
		t.Errorf("after revertStep n1:\n%s", back.Data)
	}
	for _, id := range []string{"n9", "s9", "x"} {
		_ = editErr(t, threeSteps, `[{"op":"revertStep","id":"`+id+`"}]`)
	}
	// The same, for a leaf: revert puts the running value back, or takes the key out.
	leaf := edit(t, threeSteps, "", nil, `[{"op":"set","path":["Steps",0,"Filter","Builtin","StationID"],"value":"X"},{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":5},{"op":"revert","path":["Steps",0,"Filter","Builtin","StationID"]},{"op":"revert","path":["Steps",0,"Filter","Builtin","MinTextLength"]}]`)
	if !leaf.SameAsRunning {
		t.Errorf("after revert:\n%s", leaf.Data)
	}
}

func TestStepIDsRebuiltAtStart(t *testing.T) {
	const draft = `Steps:
  - Send:
      Webhook: {URL: "http://hook.invalid/"}
  - Annotate:
      Tar1090: {URL: "http://changed.invalid/"}
  - Send:
      Discord: {URL: "http://discord.invalid/"}
`
	table := config.RebuildStepTable(config.StepNodes([]byte(threeSteps)), config.StepNodes([]byte(draft)), nil, nil)
	got := &config.Edit{Data: []byte(draft), Table: table}
	// The identical step is matched first; the changed one by its module; the new one is new.
	want := []string{"s3/s3/same", "s2/s2/changed", "n1/-/added"}
	if !slices.Equal(states(got, threeSteps), want) {
		t.Errorf("got %v, want %v", states(got, threeSteps), want)
	}
	if !slices.Equal(table.Deleted, []string{"s1"}) {
		t.Errorf("deleted %v", table.Deleted)
	}
	// What the table was, it is again after a restart when no step moved or changed twice.
	first := edit(t, threeSteps, "", nil, `[{"op":"deleteStep","index":0},{"op":"insertStep","index":1,"step":{"Send":{"Discord":{"URL":"http://discord.invalid/"}}}}]`)
	again := config.RebuildStepTable(config.StepNodes([]byte(threeSteps)), config.StepNodes(first.Data), nil, nil)
	if !slices.Equal(states(&config.Edit{Data: first.Data, Table: again}, threeSteps), states(first, threeSteps)) {
		t.Errorf("rebuilt %v, was %v", states(&config.Edit{Data: first.Data, Table: again}, threeSteps), states(first, threeSteps))
	}
	// A step that is an alias is matched as what it names.
	const aliased = "Steps:\n  - &a\n    Filter: {Builtin: {StationID: A}}\n  - *a\n"
	rebuilt := config.RebuildStepTable(config.StepNodes([]byte(aliased)), config.StepNodes([]byte(aliased)), nil, nil)
	if rebuilt.Steps[0].ID != "s1" || rebuilt.Steps[1].ID != "s2" {
		t.Errorf("%+v", rebuilt.Steps)
	}
}

// Changes are listed for each setting and each item, with the step they are in
// and no secret in what they show.
func TestChangesPerItem(t *testing.T) {
	const running = `Steps:
  - Send:
      Webhook:
        URL: http://hook.invalid/
        Headers:
          - Name: X-One
            Value: one-secret
          - Name: X-Two
            Value: two-secret
  - Filter:
      Builtin: {StationID: TEST-1}
`
	got := edit(t, running, "", nil, `[
	  {"op":"set","path":["Steps",0,"Send","Webhook","URL"],"value":"http://new.invalid/"},
	  {"op":"set","path":["Steps",0,"Send","Webhook","Headers",0,"Value"],"value":"five-secret"},
	  {"op":"set","path":["Steps",0,"Send","Webhook","Headers",1,"Value"],"value":"three-secret"},
	  {"op":"insertItem","path":["Steps",0,"Send","Webhook","Headers"],"index":2,"value":{"Name":"X-Three","Value":"four-secret"}},
	  {"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"},
	  {"op":"deleteStep","index":1},
	  {"op":"insertStep","index":1,"step":{"Filter":{"Builtin":{"StationID":"B"}}}}
	]`)
	changes := config.Changes([]byte(running), got.Data, got.Table)
	text, _ := json.Marshal(changes)
	for _, secret := range []string{"one-secret", "two-secret", "three-secret", "four-secret", "five-secret"} {
		if strings.Contains(string(text), secret) {
			t.Errorf("the changes hold %s: %s", secret, text)
		}
	}
	type key struct{ kind, path string }
	found := map[key]string{}
	for _, c := range changes {
		id := "-"
		if c.StepID != nil {
			id = *c.StepID
		}
		found[key{c.Kind, pathString(c.Path)}] = id
	}
	for k, id := range map[key]string{
		{"set", "ACARSProcessorSettings.LogLevel"}:      "-",
		{"set", "Steps.0.Send.Webhook.URL"}:             "s1",
		{"set", "Steps.0.Send.Webhook.Headers.0.Value"}: "s1",
		{"set", "Steps.0.Send.Webhook.Headers.1.Value"}: "s1",
		{"itemAdded", "Steps.0.Send.Webhook.Headers.2"}: "s1",
		{"stepAdded", "Steps.1"}:                        "n1",
		{"stepDeleted", "Steps.1"}:                      "s2",
	} {
		if found[k] != id {
			t.Errorf("%v: step %q, want %q (all: %v)", k, found[k], id, found)
		}
	}
	if len(changes) != len(found) || len(changes) != 7 {
		t.Errorf("%d changes: %s", len(changes), text)
	}
	// A secret that was changed is a change, shown as a secret.
	for _, c := range changes {
		if pathString(c.Path) == "Steps.0.Send.Webhook.Headers.1.Value" {
			if c.From == nil || c.To == nil || !strings.Contains(string(text), `"$secret"`) {
				t.Errorf("secret change %+v", c)
			}
		}
	}
	// A move is one change, and so is a list item that moved.
	moved := edit(t, running, "", nil, `[{"op":"moveStep","from":1,"to":0},{"op":"moveItem","path":["Steps",1,"Send","Webhook","Headers"],"from":1,"to":0}]`)
	changes = config.Changes([]byte(running), moved.Data, moved.Table)
	kinds := []string{}
	for _, c := range changes {
		kinds = append(kinds, c.Kind+" "+pathString(c.Path))
	}
	if !slices.Equal(kinds, []string{"itemMoved Steps.1.Send.Webhook.Headers.1", "stepMoved Steps.0"}) && !slices.Equal(kinds, []string{"stepMoved Steps.0", "itemMoved Steps.1.Send.Webhook.Headers.1"}) {
		t.Errorf("%v", kinds)
	}
}

func pathString(path []any) string {
	var parts []string
	for _, p := range path {
		b, _ := json.Marshal(p)
		parts = append(parts, strings.Trim(string(b), `"`))
	}
	return strings.Join(parts, ".")
}
