package config_test

import (
	"strings"
	"testing"
)

const undoStep = `{"Send":{"Webhook":{"URL":"https://example.invalid/hook"}}}`

// Undoing what the draft added leaves no trace: the container the addition made
// goes with its last item, so the draft is the running config again.
func TestUndoLeavesNoTrace(t *testing.T) {
	const noSteps = "ACARSProcessorSettings:\n  LogLevel: warn\n"
	const oneHook = "ACARSProcessorSettings:\n  LogLevel: warn\nSteps:\n  - Send:\n      Webhook:\n        URL: https://example.invalid/hook\n"
	insert := `[{"op":"insertStep","index":0,"step":` + undoStep + `}]`
	cases := []struct {
		name, running, first, then string
	}{
		{"insertStep then deleteStep", noSteps, insert, `[{"op":"deleteStep","index":0}]`},
		{"insertStep then deleteItem", noSteps, insert, `[{"op":"deleteItem","path":["Steps"],"index":0}]`},
		{"insertItem into a list the file did not have, then deleteItem", oneHook,
			`[{"op":"insertItem","path":["Steps",0,"Send","Webhook","Headers"],"index":0,"value":{"Name":"X-One","Value":"v"}}]`,
			`[{"op":"deleteItem","path":["Steps",0,"Send","Webhook","Headers"],"index":0}]`},
		{"a key set then unset", noSteps,
			`[{"op":"set","path":["ACARSProcessorSettings","Database","Enabled"],"value":false}]`,
			`[{"op":"unset","path":["ACARSProcessorSettings","Database","Enabled"]}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name+" in two requests", func(t *testing.T) {
			first := edit(t, tc.running, "", nil, tc.first)
			if first.SameAsRunning {
				t.Fatalf("the first request is no change:\n%s", first.Data)
			}
			second := edit(t, tc.running, string(first.Data), first.Table, tc.then)
			if !second.SameAsRunning {
				t.Errorf("a trace is left:\n%s", second.Data)
			}
		})
		t.Run(tc.name+" in one request", func(t *testing.T) {
			both := strings.TrimSuffix(tc.first, "]") + "," + strings.TrimPrefix(tc.then, "[")
			if got := edit(t, tc.running, "", nil, both); !got.SameAsRunning {
				t.Errorf("a trace is left:\n%s", got.Data)
			}
		})
	}
	t.Run("insertStep then revertStep", func(t *testing.T) {
		first := edit(t, noSteps, "", nil, insert)
		id := first.Table.Steps[0].ID
		second := edit(t, noSteps, string(first.Data), first.Table, `[{"op":"revertStep","id":"`+id+`"}]`)
		if !second.SameAsRunning {
			t.Errorf("a trace is left:\n%s", second.Data)
		}
	})
}

// A list that the running file holds empty is kept as it is.
func TestUndoKeepsWhatTheFileHoldsEmpty(t *testing.T) {
	const running = "# mine\nSteps: []\n"
	first := edit(t, running, "", nil, `[{"op":"insertStep","index":0,"step":`+undoStep+`}]`)
	second := edit(t, running, string(first.Data), first.Table, `[{"op":"deleteStep","index":0}]`)
	if !second.SameAsRunning || !strings.Contains(string(second.Data), "Steps: []") {
		t.Errorf("the empty list is not kept (same %v):\n%s", second.SameAsRunning, second.Data)
	}
	// A step that the running file has, deleted down to nothing, leaves its list.
	const one = "Steps:\n  - Send:\n      Webhook:\n        URL: https://example.invalid/hook\n"
	got := edit(t, one, "", nil, `[{"op":"deleteStep","index":0}]`)
	if got.SameAsRunning || !strings.Contains(string(got.Data), "Steps") {
		t.Errorf("deleting a running step is not a change, or the list is gone:\n%s", got.Data)
	}
}
