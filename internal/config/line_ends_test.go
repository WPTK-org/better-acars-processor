package config_test

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// The YAML library ends a line at each of these. An editor does so at the first three only.
var (
	lineEnds     = []string{"\r\n", "\n", "\r", "\u0085", "\u2028", "\u2029"}
	editorsKnow  = 3
	libraryLines = regexp.MustCompile("[^\n\r\u0085\u2028\u2029]*(?:\r\n|[\n\r\u0085\u2028\u2029])|[^\n\r\u0085\u2028\u2029]+$")
)

// linesOf is the lines of text as the YAML library counts them, each with its end.
func linesOf(text string) []string { return libraryLines.FindAllString(text, -1) }

// everyLineEnd is text with its line ends turned into all there are, one after the other,
// but for \r\n: a file with one has it everywhere after an edit.
func everyLineEnd(text string) string {
	var out strings.Builder
	last := ""
	for i, line := range strings.SplitAfter(text, "\n") {
		line, ended := strings.CutSuffix(line, "\n")
		end := lineEnds[1+i%(len(lineEnds)-1)]
		if line == "" && last == "\r" && end == "\n" {
			end = "\r"
		}
		if out.WriteString(line); ended {
			out.WriteString(end)
			last = end
		}
	}
	return out.String()
}

// A config is shown with the same settings, and no other comments in a step, whatever its
// lines end with. The library loses some that an end it alone knows is after.
func TestConfigIsShownWhateverItsLinesEndWith(t *testing.T) {
	texts := map[string][2]string{"every end": {everyLineEnd(awkwardComments), awkwardComments}}
	for _, end := range lineEnds {
		for name, text := range map[string]string{
			"after a comment": "# a|\nSteps:\n  - Filter: {Builtin: {Labels: ['H1']}}\n",
			"between steps":   "Steps:\n  - Filter: {Builtin: {Labels: ['H1']}}\n|  # two\n  - Filter: {Builtin: {HasText: true}}\n",
			"all":             "Steps:|  - Filter: {Builtin: {Labels: ['H1']}}|",
		} {
			texts[fmt.Sprintf("%s, %q", name, end)] = [2]string{strings.ReplaceAll(text, "|", end), strings.ReplaceAll(text, "|", "\n")}
		}
	}
	shown := func(text string) (string, []map[string]int) {
		view, comments := config.View([]byte(text), ""), []map[string]int{}
		for _, step := range view.Steps {
			comments = append(comments, commentLines(step))
		}
		// A text keeps the last two of the ends.
		return strings.NewReplacer("\u2028", "\n", "\u2029", "\n").Replace(fmt.Sprint(view.File)), comments
	}
	for name, c := range texts {
		t.Run(name, func(t *testing.T) {
			got, comments := shown(c[0])
			want, there := shown(c[1])
			if got != want {
				t.Errorf("got\n%s\nnot\n%s", got, want)
			}
			for i, said := range comments {
				for comment, times := range said {
					if there[i][comment] != times {
						t.Errorf("step %d has %q %d times, not %d", i+1, comment, times, there[i][comment])
					}
				}
			}
		})
	}
}

// Windows programs write a byte order mark at the start of a file. The first line is read
// as without it, and an edit leaves it where it is.
func TestByteOrderMarkStays(t *testing.T) {
	const mark = "\ufeff"
	example, err := os.ReadFile("../../examples/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	level := config.Op{Op: "set", Path: []any{"ACARSProcessorSettings", "LogLevel"}, Value: "debug"}
	for name, text := range map[string]string{
		"only comments":       "# " + strings.ReplaceAll(strings.TrimSpace(string(example)), "\n", "\n# ") + "\n",
		"a comment first":     "# My config\nACARSProcessorSettings: {LogLevel: info}\nSteps: []\n",
		"the setting first":   "LogLevel: info\nACARSProcessorSettings: {LogLevel: info}\nSteps: []\n",
		"as Windows saves it": "# My config\r\n\r\nACARSProcessorSettings:\r\n  # Low.\r\n  LogLevel: info\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			got := draftOf(t, mark+text, level)
			if want := mark + draftOf(t, text, level); got != want {
				t.Errorf("got\n%q\nnot\n%q", got, want)
			}
			have := commentLines(got)
			for comment, times := range commentLines(text) {
				if have[comment] != times {
					t.Errorf("%q is there %d times, not %d", comment, have[comment], times)
				}
			}
		})
	}
}

// A text of several lines keeps the ends that the library keeps, also when it is written
// anew, and what stands under it is edited where it is.
func TestLineEndsInAPromptStay(t *testing.T) {
	const under = "\n  # two\n  - Filter: {Builtin: {Labels: ['H1']}}\n"
	model := []any{"Steps", 0, "Filter", "LLM", "Model"}
	label := []any{"Steps", 1, "Filter", "Builtin", "Labels", 0}
	for _, end := range []string{"\u2028", "\u2029"} {
		for name, step := range map[string]string{
			"in quotes":     `Steps:|n  - Filter: {LLM: {Model: m, UserPrompt: "one|two"}}`,
			"in single":     `Steps:|n  - Filter: {LLM: {Model: m, UserPrompt: 'one|two'}}`,
			"with no quote": "Steps:\n  - Filter:\n      LLM:\n        Model: m\n        UserPrompt: one|          two",
			"in a block":    "Steps:\n  - Filter:\n      LLM:\n        UserPrompt: |-\n          one#          two\n        Model: m",
		} {
			mark := "|"
			if name == "in a block" {
				mark = "#"
			}
			text := strings.ReplaceAll(strings.ReplaceAll(step, "|n", "\n"), mark, end) + under
			t.Run(fmt.Sprintf("%s, %q", name, end), func(t *testing.T) {
				prompt := func(text string) any {
					step := config.View([]byte(text), "").File.(map[string]any)["Steps"].([]any)[0]
					return step.(map[string]any)["Filter"].(map[string]any)["LLM"].(map[string]any)["UserPrompt"]
				}
				if got := prompt(text); got != "one"+end+"two" {
					t.Fatalf("read as %q", got)
				}
				if got, want := draftOf(t, text, config.Op{Op: "set", Path: label, Value: "SA"}), strings.Replace(text, "'H1'", "SA", 1); got != want {
					t.Errorf("got\n%q\nnot\n%q", got, want)
				}
				got := draftOf(t, text, config.Op{Op: "set", Path: model, Value: "n"})
				if prompt(got) != "one"+end+"two" || !strings.HasSuffix(got, under) {
					t.Errorf("got\n%q", got)
				}
			})
		}
	}
}

// The library loses a comment under one that ends with such an end. An edit of the step moves
// it out of the step then, and the step that is put back does not bring it once more.
func TestCommentTheLibraryLosesStaysOnce(t *testing.T) {
	const text = "Steps:\n- Send:\n    Discord:\n      MessageGoTemplate: |\n        one\n    # Webhook:\u2028    #   URL: x\n\n- Filter:\n    Builtin:\n      HasText: true\n"
	zero, last := 0, 2
	yaml := strings.Replace(config.View([]byte(text), "").Steps[0], "one", "two", 1)
	ops := []config.Op{
		{Op: "insertStep", Index: &last, Step: map[string]any{"Send": map[string]any{"Webhook": map[string]any{"Method": "PUT"}}}},
		{Op: "setStepYAML", Index: &zero, YAML: yaml},
		{Op: "revertStep", ID: "s1"},
	}
	for n := range ops {
		if got := draftOf(t, text, ops[:n+1]...); strings.Count(got, "#   URL: x") != 1 {
			t.Errorf("after %s\n%q", ops[n].Op, got)
		}
	}
}

// A line in a warning or an error is the one an editor shows.
func TestLineOfAProblemIsTheOneAnEditorShows(t *testing.T) {
	for name, c := range map[string]struct {
		text string
		// known is the line of the problem when an editor ends a line at each |, and other
		// when it does not.
		known, other int
		said         string
	}{
		"not a setting":       {"# a|# b\nSteps: []|Nope: 1\n", 4, 2, "Nope is not a setting"},
		"a value":             {"# a|# b\nSteps:|  - Filter: {Builtin: {HasText: 5}}\n", 4, 2, "Filter.Builtin.HasText must be"},
		"set twice":           {"Digest: {}|Steps: []\n# a|Steps: []\n", 4, 2, `"Steps" is set twice in one mapping, first on line `},
		"a second document":   {"# a|Steps: []\n---\n# b|x: 1\n", 5, 3, "a second YAML document"},
		"what is not YAML":    {"# a|# b\nSteps:|  - 'one' two\n", 4, 2, "did not find expected"},
		"what has no end":     {"# a|# b\nSteps: 'one\n", 3, 2, "found unexpected end of stream"},
		"no such anchor":      {"# a|# b\nSteps:|  - Filter: *none|", 4, 2, "no anchor has its name"},
		"a variable":          {"# a|# b\nSteps: []|# ${ c\n", 4, 2, "a ${ is not followed by"},
		"what is no settings": {"# a|# b\n- 1\n", 3, 2, "it must be settings"},
	} {
		for i, end := range lineEnds {
			t.Run(fmt.Sprintf("%s, %q", name, end), func(t *testing.T) {
				text, line := strings.ReplaceAll(c.text, "|", end), c.known
				if i >= editorsKnow {
					line = c.other
				}
				_, warnings, err := config.Parse([]byte(text), "", config.Options{Sandbox: true})
				said := fmt.Sprint(err, "\n", strings.Join(warnings, "\n"))
				if want := fmt.Sprintf("line %d: ", line); !strings.Contains(said, want) || !strings.Contains(said, c.said) {
					t.Errorf("%q is said to have\n%s\nand not %q", text, said, want+"... "+c.said)
				}
			})
		}
	}
}

// The same for the YAML of one step.
func TestLineOfAProblemInAStepIsTheOneAnEditorShows(t *testing.T) {
	const text = "Steps:\n  - Filter: {Builtin: {HasText: true}}\n"
	zero := 0
	for name, step := range map[string]string{
		"an alias":         "# a|# b\nFilter: *none\n",
		"an anchor":        "# a|# b\nFilter: &one {}\n",
		"no mapping":       "# a|# b\n- 1\n",
		"what is not YAML": "# a|# b\n- 'one' two\n",
		"two documents":    "# a|# b\nFilter: {}\n--- 1\n",
	} {
		for i, end := range lineEnds {
			t.Run(fmt.Sprintf("%s, %q", name, end), func(t *testing.T) {
				_, err := config.ApplyOps([]byte(text), nil, nil, []config.Op{{Op: "setStepYAML", Index: &zero, YAML: strings.ReplaceAll(step, "|", end)}}, t.TempDir())
				want := 3
				if name == "two documents" {
					want = 4
				}
				if i >= editorsKnow {
					want--
				}
				if problem := (*config.YAMLError)(nil); !errors.As(err, &problem) || problem.Line != want {
					t.Errorf("%v, not line %d", err, want)
				}
			})
		}
	}
}
