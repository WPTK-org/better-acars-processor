package config_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// A list of steps that is an alias, or is merged in, is edited like any other.
func TestStepsFromAnAnchorAreEdited(t *testing.T) {
	const first, second = "Filter: {Builtin: {HasText: true}}", "Filter: {Builtin: {HasText: false}}"
	for name, running := range map[string]string{
		"alias": "x-steps: &steps\n  - " + first + "\n  - " + second + "\nSteps: *steps\n",
		"merge": "x-all: &all\n  Steps:\n    - " + first + "\n    - " + second + "\n<<: *all\n",
	} {
		if n := len(config.StepNodes([]byte(running))); n != 2 {
			t.Errorf("%s: %d steps, not 2", name, n)
		}
		for ops, want := range map[string]struct{ ids, values string }{
			`[{"op":"deleteStep","index":0}]`:                      {"s2", "false"},
			`[{"op":"moveStep","from":1,"to":0}]`:                  {"s2 s1", "false true"},
			`[{"op":"insertStep","index":2,"step":{"Redact":{}}}]`: {"s1 s2 n1", "true false <nil>"},
			`[{"op":"set","path":["Steps",0,"Filter","Builtin","HasText"],"value":false},{"op":"revert","path":["Steps",0,"Filter"]}]`: {"s1 s2", "true false"},
			`[{"op":"deleteStep","index":0},{"op":"revertStep","id":"s1"}]`:                                                            {"s1 s2", "true false"},
		} {
			var list []config.Op
			if err := json.Unmarshal([]byte(ops), &list); err != nil {
				t.Fatal(err)
			}
			got, err := config.ApplyOps([]byte(running), nil, nil, list, t.TempDir())
			if err != nil {
				t.Errorf("%s %s: %v", name, ops, err)
				continue
			}
			var ids, values []string
			for _, e := range got.Table.Steps {
				ids = append(ids, e.ID)
			}
			c, _, err := load(t, string(got.Data))
			if err != nil {
				t.Errorf("%s %s: the draft is not read: %v\n%s", name, ops, err, got.Data)
			}
			for _, s := range c.Steps {
				text := "<nil>"
				if has := s.Filter.Builtin.HasText; has != nil && *has {
					text = "true"
				} else if has != nil {
					text = "false"
				}
				values = append(values, text)
			}
			if strings.Join(ids, " ") != want.ids || strings.Join(values, " ") != want.values {
				t.Errorf("%s %s: steps %q with %q, want %q with %q\n%s", name, ops, ids, values, want.ids, want.values, got.Data)
			}
		}
	}
}
