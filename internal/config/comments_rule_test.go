package config_test

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// awkwardComments has comments where the YAML library ties them to another entry than
// a reader does: with an empty line under them, in the first column, twice the same,
// after a key, in an anchor and beside a merge.
const awkwardComments = `# one

# two

# three
ACARSProcessorSettings: # all
  # a

  # b
  LogLevel: info # low
# out
  # c

  Database: # kept
    # d

    Enabled: true
    #
    # f
    #
  ACARSHub: # the hub

    # g
    ACARS: # first
      # h
      Host: router.invalid

      # i

      Port: 15550
    #
    # f
    #
x-base: &base # base

  # in base

  Method: PUT # put
  # same
x-more: &more
  # in more
  <<: *base
  # after merge
  Public: true
Steps: # in order

  # j

  # k
  - Filter: # f1
      # l
      Builtin:
# m
        Labels: # list

          # n

          - H1 # n1

          # o
          - H2
          # same
        # p
        HasText: true
  # same

  # same
  - Send: # to the channel
      # q

      Webhook:
        # r
        <<: *more
        # s

        URL: https://hooks.invalid/a
        # t
      # u

      # v
      Discord:
        URL: https://hooks.invalid/b

# w
        # x
        MessageGoTemplate: | # text
          # not a comment

          text
        # y
      # z
    # same
  # end 1

  # end 2
# end 3
`

func commentLines(text string) map[string]int {
	count := map[string]int{}
	for _, l := range linesOf(strings.TrimPrefix(text, "\ufeff")) {
		// One after a dash is alone on its line too.
		if l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "- ")); strings.HasPrefix(l, "#") {
			count[l]++
		}
	}
	return count
}

// ruleTexts are the configs that the rules for every edit are tried on.
func ruleTexts(t *testing.T) map[string]string {
	t.Helper()
	texts := map[string]string{"awkward": awkwardComments, "commented": commentedConfig, "awkward, Windows": "\ufeff" + strings.ReplaceAll(awkwardComments, "\n", "\r\n"), "awkward, every line end": everyLineEnd(awkwardComments)}
	for _, name := range []string{"examples/config.yaml", "examples/config_example.yaml", "examples/config_all_options.yaml", "docs/demo/config.yaml", "testdata/gui/config.yaml", "testdata/upstream-v2.0.3-config.yaml"} {
		data, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		texts[name] = string(data)
	}
	return texts
}

// fewWithRace leaves only few of the texts when the race detector is on. A rule for every
// edit works on one goroutine, where the detector finds nothing and takes four times as
// long. CI also runs the tests without it, on Windows, and there all texts are tried.
func fewWithRace(t *testing.T, texts map[string]string, few ...string) map[string]string {
	t.Helper()
	left := map[string]string{}
	for _, name := range few {
		text, ok := texts[name]
		if !ok {
			t.Fatalf("there is no text %q", name)
		}
		left[name] = text
	}
	if testutil.Race {
		return left
	}
	return texts
}

// A comment line is in the file as often after an edit as before it, however often
// the edit is made, whatever it is and wherever the comment stands. Those of what an
// edit takes away go with it, and come back with a step.
func TestEveryCommentStaysAsOftenAsItWas(t *testing.T) {
	t.Parallel()
	number := func(n int) *int { return &n }
	for name, text := range fewWithRace(t, ruleTexts(t), "awkward", "commented") {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			view := config.View([]byte(text), dir)
			// What there is to edit.
			var switches, lists, blocks [][]any
			items := map[string][]any{}
			on := map[string]bool{}
			var walk func(v any, path []any)
			walk = func(v any, path []any) {
				path = slices.Clone(path)
				switch v := v.(type) {
				case bool:
					switches, on[fmt.Sprint(path)] = append(switches, path), v
				case []any:
					if len(path) > 1 && len(v) > 0 {
						lists, items[fmt.Sprint(path)] = append(lists, path), v
					}
					for i, child := range v {
						walk(child, append(path, i))
					}
				case map[string]any:
					if len(path) == 2 && path[0] != "Steps" {
						blocks = append(blocks, path)
					}
					for _, key := range slices.Sorted(maps.Keys(v)) {
						walk(v[key], append(path, key))
					}
				}
			}
			walk(view.File, nil)
			last := len(view.Steps) - 1
			for kind, edits := range map[string]func(round int, now string) []config.Op{
				"set": func(round int, _ string) (ops []config.Op) {
					for _, path := range switches {
						ops = append(ops, config.Op{Op: "set", Path: path, Value: on[fmt.Sprint(path)] == (round%2 == 1)})
					}
					return ops
				},
				"a whole list": func(round int, _ string) (ops []config.Op) {
					for _, path := range lists {
						list := slices.Clone(items[fmt.Sprint(path)])
						if _, isText := list[0].(string); isText {
							list = append(list, fmt.Sprint("ZZ", round))
						}
						ops = append(ops, config.Op{Op: "set", Path: path, Value: list})
					}
					return ops
				},
				"add": func(round int, _ string) (ops []config.Op) {
					for _, path := range lists {
						if _, isText := items[fmt.Sprint(path)][0].(string); isText {
							ops = append(ops, config.Op{Op: "insertItem", Path: path, Index: number(round % 2), Value: fmt.Sprint("ZZ", round)})
						}
					}
					return append(ops, config.Op{Op: "insertStep", Index: number(last + 1 + round), Step: map[string]any{"Filter": map[string]any{"Builtin": map[string]any{"HasText": true}}}})
				},
				"move": func(round int, _ string) (ops []config.Op) {
					for _, path := range lists {
						from, to := 0, len(items[fmt.Sprint(path)])-1
						if round%2 == 1 {
							from, to = to, from
						}
						ops = append(ops, config.Op{Op: "moveItem", Path: path, From: &from, To: &to})
					}
					return ops
				},
				"move a step": func(int, string) []config.Op {
					return []config.Op{{Op: "moveStep", From: number(0), To: number(last)}}
				},
				"remove": func(round int, _ string) (ops []config.Op) {
					for _, path := range blocks {
						ops = append(ops, config.Op{Op: []string{"unset", "revert"}[round%2], Path: path})
					}
					return ops
				},
				"remove a setting": func(round int, _ string) (ops []config.Op) {
					for _, path := range switches {
						ops = append(ops, config.Op{Op: []string{"unset", "revert"}[round%2], Path: path})
					}
					return ops
				},
				"remove a step": func(round int, _ string) []config.Op {
					if round%2 == 1 {
						return []config.Op{{Op: "revertStep", ID: fmt.Sprint("s", last+1)}, {Op: "revertStep", ID: "s1"}}
					}
					return []config.Op{{Op: "deleteStep", Index: number(last)}, {Op: "deleteStep", Index: number(0)}}
				},
				"YAML": func(round int, now string) (ops []config.Op) {
					for i, step := range config.View([]byte(now), dir).Steps {
						was, is := fmt.Sprint("M", round-1), fmt.Sprint("M", round)
						switch {
						case strings.Contains(step, was):
							step = strings.Replace(step, was, is, 1)
						case !strings.Contains("\n"+step, "\nFilter:"):
							step += "Filter:\n  Builtin:\n    StationID: " + is + "\n"
						case !strings.Contains("\n"+step, "\nSend:"):
							step += "Send:\n  Webhook:\n    Method: " + is + "\n"
						}
						if len(step) < config.MaxStepYAML {
							ops = append(ops, config.Op{Op: "setStepYAML", Index: &i, YAML: step})
						}
					}
					return ops
				},
			} {
				t.Run(kind, func(t *testing.T) {
					t.Parallel()
					var draft []byte
					var table *config.StepTable
					// What is left of the comments when the entries are away.
					var away map[string]int
					before, now := commentLines(text), text
					refused := map[string]bool{}
					name := func(op config.Op) string { return fmt.Sprint(op.Op, op.Path) }
					for round := range 5 {
						ops := slices.DeleteFunc(edits(round, now), func(op config.Op) bool { return refused[name(op)] })
						got, err := config.ApplyOpsConfirmed([]byte(text), draft, table, ops, dir, true)
						// One that this config does not take is left out.
						for problem := (*config.OpError)(nil); errors.As(err, &problem) && problem.Index < len(ops); {
							refused[name(ops[problem.Index])] = true
							ops = slices.Delete(ops, problem.Index, problem.Index+1)
							got, err = config.ApplyOpsConfirmed([]byte(text), draft, table, ops, dir, true)
						}
						if err != nil {
							t.Fatalf("time %d: %v", round+1, err)
						}
						if len(ops) == 0 {
							break
						}
						draft, table, now = got.Data, got.Table, string(got.Data)
						want, have := before, commentLines(now)
						if strings.HasPrefix(kind, "remove") {
							if away == nil {
								away = have
							}
							if kind != "remove a step" || round%2 == 0 {
								want = away
							}
						}
						for line := range maps.Keys(before) {
							if have[line] != want[line] || have[line] > before[line] {
								t.Errorf("time %d: %q is there %d times, not %d", round+1, line, have[line], want[line])
							}
						}
						if t.Failed() {
							t.Fatal(now)
						}
					}
				})
			}
		})
	}
}

// draftOf is text after each of the requests, one after the other.
func draftOf(t *testing.T, text string, requests ...config.Op) string {
	t.Helper()
	got := &config.Edit{}
	for _, op := range requests {
		var err error
		if got, err = config.ApplyOps([]byte(text), got.Data, got.Table, []config.Op{op}, t.TempDir()); err != nil {
			t.Fatalf("%+v: %v", op, err)
		}
	}
	return string(got.Data)
}

// The page sends a list whole. The items that are in it still stay as they are written.
func TestListSentWholeKeepsTheLinesOfItsItems(t *testing.T) {
	const text = `Steps:
  - Filter:
      Builtin:
        Labels:
          # Position reports.
          - H1 # most of them
          - "Q0"

          # Weather.
          - 'RA'
          # - SA
        HasText: true
`
	const from = `          # Position reports.
          - H1 # most of them
          - "Q0"

          # Weather.
          - 'RA'
          # - SA
`
	for name, c := range map[string]struct {
		list []any
		want string
	}{
		"one more": {[]any{"H1", "Q0", "RA", "SQ"}, `          # Position reports.
          - H1 # most of them
          - "Q0"

          # Weather.
          - 'RA'
          # - SA

          - SQ
`},
		"one more in front": {[]any{"SQ", "H1", "Q0", "RA"}, `          - SQ

          # Position reports.
          - H1 # most of them
          - "Q0"

          # Weather.
          - 'RA'
          # - SA
`},
		"one changed": {[]any{"H1", "Q1", "RA"}, `          # Position reports.
          - H1 # most of them
          - Q1

          # Weather.
          - 'RA'
          # - SA
`},
		"one fewer": {[]any{"H1", "RA"}, `          # Position reports.
          - H1 # most of them
          # Weather.
          - 'RA'
          # - SA
`},
		"in another order": {[]any{"RA", "H1", "Q0"}, `          # Weather.
          - 'RA'

          # Position reports.
          - H1 # most of them
          - "Q0"
          # - SA
`},
	} {
		t.Run(name, func(t *testing.T) {
			got := draftOf(t, text, config.Op{Op: "set", Path: []any{"Steps", 0, "Filter", "Builtin", "Labels"}, Value: c.list})
			if want := strings.Replace(text, from, c.want, 1); got != want {
				t.Errorf("got\n%s\nnot\n%s", got, want)
			}
		})
	}
}

// The comment after a key stays when the last thing under the key is taken out, and
// when something is put there again.
func TestCommentAfterAKeyStaysWithNothingUnderIt(t *testing.T) {
	const text = `ACARSProcessorSettings:
  ACARSHub: # the hub
    ACARS: # first
      Host: router.invalid
Steps: # in order
  - Send: # to the channel
      Webhook:
        Method: PUT
`
	step := []any{"Steps", 0, "Send"}
	hub := []any{"ACARSProcessorSettings", "ACARSHub"}
	zero := 0
	for name, c := range map[string]struct {
		ops  []config.Op
		want string
	}{
		"a value": {[]config.Op{{Op: "unset", Path: append(step, "Webhook")}}, "Send: {} # to the channel\n"},
		"a value put back": {[]config.Op{{Op: "unset", Path: append(step, "Webhook")}, {Op: "set", Path: append(step, "Webhook", "Method"), Value: "PUT"}},
			"Send: # to the channel\n      Webhook:\n        Method: PUT\n"},
		"a step":             {[]config.Op{{Op: "deleteStep", Index: &zero}}, "Steps: [] # in order\n"},
		"a step put back":    {[]config.Op{{Op: "deleteStep", Index: &zero}, {Op: "revertStep", ID: "s1"}}, text[strings.Index(text, "Steps"):]},
		"a feed":             {[]config.Op{{Op: "unset", Path: append(hub, "ACARS")}}, "ACARSHub: {} # the hub\n"},
		"what a feed has":    {[]config.Op{{Op: "unset", Path: append(hub, "ACARS", "Host")}}, "ACARSHub: # the hub\n    ACARS: {} # first\n"},
		"a feed put back":    {[]config.Op{{Op: "unset", Path: append(hub, "ACARS")}, {Op: "revert", Path: append(hub, "ACARS")}}, "ACARSHub: # the hub\n    ACARS:\n      Host: router.invalid\n"},
		"what it has, again": {[]config.Op{{Op: "unset", Path: append(hub, "ACARS", "Host")}, {Op: "set", Path: append(hub, "ACARS", "Port"), Value: 5550}}, "ACARSHub: # the hub\n    ACARS: # first\n      Port: 5550\n"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := draftOf(t, text, c.ops...); !strings.Contains(got, c.want) {
				t.Errorf("got\n%s\nwithout\n%s", got, c.want)
			}
		})
	}
}

// A step that is moved goes with what is said above it and in it. A step below it that
// is switched off by commenting it out stays where it is.
func TestMovedStepLeavesTheOneSwitchedOffBelowIt(t *testing.T) {
	const text = `Steps:
  # Text.
  - Filter:
      Builtin:
        HasText: true
        # Emergency: true
  # - Filter:
  #     Builtin:
  #       Emergency: true

  - Annotate:
      Label:
        Enabled: true

  # The channel.
  - Send:
      Webhook:
        URL: https://hooks.invalid/a
`
	const want = `Steps:
  # - Filter:
  #     Builtin:
  #       Emergency: true

  - Annotate:
      Label:
        Enabled: true

  # The channel.
  - Send:
      Webhook:
        URL: https://hooks.invalid/a

  # Text.
  - Filter:
      Builtin:
        HasText: true
        # Emergency: true
`
	first, last := 0, 2
	if got := draftOf(t, text, config.Op{Op: "moveStep", From: &first, To: &last}); got != want {
		t.Errorf("got\n%s\nnot\n%s", got, want)
	}
}

// A comment that is alone on the line of a step's dash is of the step, and is there once.
func TestCommentBesideADashStaysOnce(t *testing.T) {
	const text = `Steps:
  - # Only text.
    Filter:
      Builtin:
        HasText: true
        MinTextLength: 3

  - Send:
      Webhook:
        Method: PUT
`
	zero := 0
	filter := config.Op{Op: "set", Path: []any{"Steps", 0, "Filter"}, Value: map[string]any{"Builtin": map[string]any{"HasText": true}}}
	for name, c := range map[string]struct {
		op   config.Op
		want int
	}{
		"a setting":    {config.Op{Op: "unset", Path: []any{"Steps", 0, "Filter", "Builtin", "MinTextLength"}}, 1},
		"a whole part": {filter, 1},
		"YAML":         {config.Op{Op: "setStepYAML", Index: &zero, YAML: "# Only text.\nFilter:\n  Builtin:\n    HasText: false\n"}, 1},
		"moved":        {config.Op{Op: "moveStep", From: &zero, To: new(1)}, 1},
		"deleted":      {config.Op{Op: "deleteStep", Index: &zero}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			for _, ops := range [][]config.Op{{c.op}, {c.op, {Op: "revertStep", ID: "s1"}}, {c.op, {Op: "revertStep", ID: "s1"}, filter, filter}} {
				got, want := draftOf(t, text, ops...), 1
				if len(ops) == 1 {
					want = c.want
				}
				if n := strings.Count(got, "# Only text."); n != want {
					t.Errorf("%d times after %d edits, not %d:\n%s", n, len(ops), want, got)
				}
			}
		})
	}
}

// A step that is put back brings its comments, and takes only those out of the text that
// were left when what stood after them in it was taken away, wherever they are now.
func TestStepPutBackTakesOnlyItsOwnComments(t *testing.T) {
	const first = "Steps:\n  - Filter:\n      Builtin:\n        Labels: ['H1']\n"
	const second = "\n  - Filter:\n      Builtin:\n        Labels: ['SA']\n"
	hasText := func(step int) []any { return []any{"Steps", step, "Filter", "Builtin", "HasText"} }
	zero, one, back := 0, 1, config.Op{Op: "revertStep", ID: "s2"}
	for name, c := range map[string]struct {
		text string
		ops  []config.Op
	}{
		"one between the steps": {
			first + "  # ---\n" + second + "        # ---\n        HasText: true\n",
			[]config.Op{{Op: "moveStep", From: &one, To: &zero}, {Op: "deleteStep", Index: &one}, {Op: "set", Path: hasText(0), Value: false}, back},
		},
		"one between the steps and one in the first column": {
			first + "  # ---\n" + second + "# ---\n        HasText: true\n",
			[]config.Op{{Op: "moveStep", From: &one, To: &zero}, {Op: "deleteStep", Index: &one}, {Op: "set", Path: hasText(0), Value: false}, back},
		},
		"one that another step left": {
			first + "# ---\n        HasText: true\n" + second + "# ---\n        HasText: true\n",
			[]config.Op{{Op: "unset", Path: hasText(0)}, {Op: "deleteStep", Index: &one}, back},
		},
		"its own, left where it was moved to": {
			first + "        # ---\n" + second + "# ---\n        HasText: true\n",
			[]config.Op{{Op: "moveStep", From: &one, To: &zero}, {Op: "unset", Path: hasText(0)}, {Op: "set", Path: hasText(1), Value: true}, back},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := draftOf(t, c.text, c.ops...); strings.Count(got, "# ---") != 2 {
				t.Errorf("got\n%s", got)
			}
		})
	}
}

// A comment that outlived what stood after it in its step is there already when the step
// is put back.
func TestStepPutBackBringsNoCommentTwice(t *testing.T) {
	const text = `Steps:
  - Send:
      Discord:
        URL: https://hooks.invalid/a
#        EmbedColor: 5
        MessageGoTemplate: one
        # Embed: true

  # The other one.
  - Filter:
      Builtin:
        HasText: true
`
	at := func(name string) []any { return []any{"Steps", 0, "Send", "Discord", name} }
	zero, url, template := 0, config.Op{Op: "unset", Path: at("URL")}, config.Op{Op: "unset", Path: at("MessageGoTemplate")}
	remove, back := config.Op{Op: "deleteStep", Index: &zero}, config.Op{Op: "revertStep", ID: "s1"}
	for name, ops := range map[string][]config.Op{
		"in the draft":  {template, url, back},
		"deleted":       {template, url, remove, back},
		"and once more": {template, url, remove, back, remove, back},
	} {
		t.Run(name, func(t *testing.T) {
			got := draftOf(t, text, ops...)
			for line, times := range commentLines(text) {
				if have := commentLines(got)[line]; have != times {
					t.Errorf("%q is there %d times, not %d:\n%s", line, have, times, got)
				}
			}
		})
	}
}
