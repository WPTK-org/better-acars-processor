package config_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// lineDiff is the lines that are only in a, and those that are only in b, by
// the longest run of lines they share.
func lineDiff(a, b string) (removed, added []string) {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	table := make([][]int, len(x)+1)
	for i := range table {
		table[i] = make([]int, len(y)+1)
	}
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				table[i][j] = table[i+1][j+1] + 1
			} else {
				table[i][j] = max(table[i+1][j], table[i][j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(x) && j < len(y) {
		switch {
		case x[i] == y[j]:
			i, j = i+1, j+1
		case table[i+1][j] >= table[i][j+1]:
			removed, i = append(removed, x[i]), i+1
		default:
			added, j = append(added, y[j]), j+1
		}
	}
	return append(removed, x[i:]...), append(added, y[j:]...)
}

// nonBlank is the lines that say something.
func nonBlank(lines []string) (out []string) {
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

// Hand-written configs: the blank lines, the indent, the list style and the
// spacing of comments stay as written, wherever the edit is.
var handWritten = map[string]string{
	"fourSpaces": `# Config written by hand.
ACARSProcessorSettings:
    LogLevel: info    # aligned comment
    Timezone: UTC     # another one

    Database:
        Enabled: false

Steps:
    - Filter:
          Builtin:
              StationID: TEST-1   # the station

    - Send:
          Webhook:
              URL: http://hooks.invalid/a   # the hook
              Headers:
                  - Name: X-One
                    Value: one-secret
                  - Name: X-Two
                    Value: two-secret

    - Send:
          Discord:
              URL: http://discord.invalid/x
`,
	"undentedDashes": `ACARSProcessorSettings:
  LogLevel: info
  Timezone: UTC

Steps:
- Filter:
    Builtin:
      StationID: TEST-1

- Send:
    Webhook:
      URL: http://hooks.invalid/a
      Headers:
      - Name: X-One
        Value: one-secret
      - Name: X-Two
        Value: two-secret

- Send:
    Discord: {URL: "http://discord.invalid/x"}
`,
	"blankAndComments": `# first

ACARSProcessorSettings:   # settings
  LogLevel: info          # how loud
  Timezone: UTC

# The steps.
Steps:

  # one
  - Filter:
      Builtin:
        StationID: "TEST-1"

  # two
  - Send:
      Webhook:
        URL: 'http://hooks.invalid/a'
        Headers:
          - {Name: X-One, Value: one-secret}
          - {Name: X-Two, Value: two-secret}

  # three
  - Send:
      Discord:
        URL: http://discord.invalid/x
`,
}

func crlf(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

// The edit changes only the lines it must: one value is one line; a move only
// moves the lines of that step; a delete only removes the lines of what it
// deletes; an insert only adds the lines of what it adds.
func TestEditChangesOnlyTheLines(t *testing.T) {
	fixtures := map[string]string{"windowsLineEnds": crlf(handWritten["fourSpaces"])}
	for name, text := range handWritten {
		fixtures[name] = text
	}
	const (
		set        = `{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}`
		headers    = `["Steps",1,"Send","Webhook","Headers"]`
		insertStep = `{"op":"insertStep","index":1,"step":{"Filter":{"Builtin":{"StationID":"NEW"}}}}`
	)
	for name, text := range fixtures {
		norm := strings.ReplaceAll(text, "\r\n", "\n")
		run := func(t *testing.T, ops string) (removed, added []string, got string) {
			t.Helper()
			got = string(edit(t, text, "", nil, "["+ops+"]").Data)
			if strings.Contains(text, "\r\n") && strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
				t.Errorf("a line end that is not Windows': %q", got)
			}
			removed, added = lineDiff(norm, strings.ReplaceAll(got, "\r\n", "\n"))
			return removed, added, got
		}
		t.Run(name+"/set", func(t *testing.T) {
			removed, added, _ := run(t, set)
			if len(removed) != 1 || len(added) != 1 || !strings.Contains(added[0], "LogLevel: debug") {
				t.Errorf("removed %q, added %q", removed, added)
			}
			// What is after the value, the spacing of the comment, stays.
			if i := strings.Index(removed[0], "info"); i >= 0 && added[0][strings.Index(added[0], "debug")+len("debug"):] != removed[0][i+len("info"):] {
				t.Errorf("the rest of the line changed: %q to %q", removed[0], added[0])
			}
		})
		t.Run(name+"/setStep", func(t *testing.T) {
			removed, added, _ := run(t, `{"op":"set","path":["Steps",0,"Filter","Builtin","StationID"],"value":"TEST-2"}`)
			if len(removed) != 1 || len(added) != 1 {
				t.Errorf("removed %q, added %q", removed, added)
			}
		})
		t.Run(name+"/moveStep", func(t *testing.T) {
			removed, added, _ := run(t, `{"op":"moveStep","from":2,"to":0}`)
			a, b := nonBlank(removed), nonBlank(added)
			slices.Sort(a)
			slices.Sort(b)
			if len(a) == 0 || !slices.Equal(a, b) {
				t.Errorf("a move changed more than the place:\nremoved %q\nadded %q", removed, added)
			}
			if len(removed) > 8 {
				t.Errorf("a move of one step took %d lines", len(removed))
			}
		})
		t.Run(name+"/deleteStep", func(t *testing.T) {
			removed, added, got := run(t, `{"op":"deleteStep","index":1}`)
			if len(added) != 0 || len(nonBlank(removed)) == 0 || strings.Contains(got, "Webhook") {
				t.Errorf("removed %q, added %q", removed, added)
			}
		})
		t.Run(name+"/deleteLastStep", func(t *testing.T) {
			removed, added, got := run(t, `{"op":"deleteStep","index":2}`)
			if len(nonBlank(added)) != 0 || len(nonBlank(removed)) == 0 || strings.Contains(got, "Discord") {
				t.Errorf("removed %q, added %q", removed, added)
			}
		})
		t.Run(name+"/insertStep", func(t *testing.T) {
			removed, added, _ := run(t, insertStep)
			if len(removed) != 0 || len(nonBlank(added)) == 0 {
				t.Errorf("removed %q, added %q", removed, added)
			}
		})
		t.Run(name+"/deleteItem", func(t *testing.T) {
			removed, added, got := run(t, `{"op":"deleteItem","path":`+headers+`,"index":0}`)
			if len(added) != 0 || len(nonBlank(removed)) == 0 || len(nonBlank(removed)) > 2 || strings.Contains(got, "one-secret") {
				t.Errorf("removed %q, added %q", removed, added)
			}
		})
		t.Run(name+"/insertItem", func(t *testing.T) {
			removed, added, _ := run(t, `{"op":"insertItem","path":`+headers+`,"index":1,"value":{"Name":"X-New","Value":"new-secret"}}`)
			if len(removed) != 0 || len(nonBlank(added)) == 0 || len(nonBlank(added)) > 3 {
				t.Errorf("removed %q, added %q", removed, added)
			}
		})
		t.Run(name+"/moveItem", func(t *testing.T) {
			removed, added, _ := run(t, `{"op":"moveItem","path":`+headers+`,"from":1,"to":0}`)
			a, b := nonBlank(removed), nonBlank(added)
			slices.Sort(a)
			slices.Sort(b)
			if len(a) == 0 || !slices.Equal(a, b) || len(a) > 3 {
				t.Errorf("removed %q, added %q", removed, added)
			}
		})
		t.Run(name+"/unset", func(t *testing.T) {
			removed, added, _ := run(t, `{"op":"unset","path":["ACARSProcessorSettings","LogLevel"]}`)
			if len(added) != 0 || len(removed) != 1 {
				t.Errorf("removed %q, added %q", removed, added)
			}
		})
		t.Run(name+"/comments", func(t *testing.T) {
			_, _, got := run(t, set+`,{"op":"deleteItem","path":`+headers+`,"index":0},`+insertStep+`,{"op":"moveStep","from":3,"to":0}`)
			for _, line := range strings.Split(norm, "\n") {
				if i := strings.Index(line, "#"); i >= 0 && !strings.Contains(line, "one-secret") {
					if !strings.Contains(strings.ReplaceAll(got, "\r\n", "\n"), line[i:]) {
						t.Errorf("the comment %q is gone", line[i:])
					}
				}
			}
		})
	}
}

// The examples that ship are edited in the same way.
func TestEditChangesOnlyTheLinesOfExamples(t *testing.T) {
	for _, name := range []string{"config.yaml", "config_example.yaml"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "examples", name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		steps := len(config.StepNodes(data))
		if steps < 3 {
			t.Fatalf("%s: %d steps", name, steps)
		}
		last := steps - 1
		t.Run(name+"/moveStep", func(t *testing.T) {
			got := string(edit(t, text, "", nil, `[{"op":"moveStep","from":0,"to":1}]`).Data)
			removed, added := lineDiff(text, got)
			a, b := nonBlank(removed), nonBlank(added)
			slices.Sort(a)
			slices.Sort(b)
			if !slices.Equal(a, b) || len(a) == 0 {
				t.Errorf("removed %q, added %q", removed, added)
			}
		})
		t.Run(name+"/deleteLast", func(t *testing.T) {
			got := string(edit(t, text, "", nil, `[{"op":"deleteStep","index":`+itoa(last)+`}]`).Data)
			removed, added := lineDiff(text, got)
			if len(added) != 0 || len(removed) == 0 {
				t.Errorf("removed %q, added %q", removed, added)
			}
		})
		t.Run(name+"/insert", func(t *testing.T) {
			got := string(edit(t, text, "", nil, `[{"op":"insertStep","index":1,"step":{"Filter":{"Builtin":{"HasText":true}}}}]`).Data)
			removed, added := lineDiff(text, got)
			if len(removed) != 0 || len(added) == 0 {
				t.Errorf("removed %q, added %q", removed, added)
			}
		})
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
