package config_test

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// commentedConfig is a config as a person keeps one: feeds, conditions and steps that
// are switched off by commenting them out, and notes over what is on.
const commentedConfig = `# My setup
ACARSProcessorSettings:
  # quiet unless something breaks
  LogLevel: info
  # ColorOutput: false
  Database:
    Enabled: true
    # Type: mariadb
    # ConnectionString: file:db.txt
  ACARSHub:
    ACARS:
      Host: router.invalid
      Port: 15550
    # VDLM2:
    #   Host: router.invalid
    #   Port: 15555
  Timezone: America/New_York

# ---- what happens to a message ----
Steps:
  # Only messages with text.
  - Filter:
      Builtin:
        HasText: true
        # Emergency: true
        FromAircraft: true
  # - Filter:
  #     Builtin:
  #       BelowDistanceMi: 100
  - Annotate:
      Tar1090:
        URL: http://tar1090.invalid
        # ReferenceGeolocation: 40.1,-74.2

  # The main channel.
  - Send:
      Discord:
        URL: https://hooks.invalid/a
        Embed: true
        # FormatText: true
        MessageGoTemplate: |
          # A heading, not a comment
          {{ .Text }}

  # Switched off for now:
  # - Send:
  #     Mastodon:
  #       Server: https://social.invalid
`

// lostComments is the comment lines of a that b has fewer of. A line of commentedConfig
// that is text of a template is not one.
func lostComments(a, b string) []string {
	count := map[string]int{}
	for l := range strings.SplitSeq(b, "\n") {
		count[strings.TrimSpace(l)]++
	}
	lost := []string{}
	for l := range strings.SplitSeq(a, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "#") {
			if count[l]--; count[l] < 0 {
				lost = append(lost, l)
			}
		}
	}
	return lost
}

func opsOf(t *testing.T, text string) []config.Op {
	t.Helper()
	var ops []config.Op
	if err := json.Unmarshal([]byte(text), &ops); err != nil {
		t.Fatal(err)
	}
	return ops
}

// No edit loses a comment line but those of what it takes away: the lines further in than
// it, and those directly above it at its column.
func TestEditKeepsTheCommentsItDoesNotName(t *testing.T) {
	step3 := func(more string) string {
		text, _ := json.Marshal("# The main channel.\nSend:\n  Discord:\n    URL: !kept\n    Embed: false\n" + more)
		return `[{"op":"setStepYAML","index":2,"yaml":` + string(text) + `}]`
	}
	const template = "    MessageGoTemplate: |\n      # A heading, not a comment\n      {{ .Text }}\n"
	for name, c := range map[string]struct {
		ops  string
		lost []string
	}{
		"change LogLevel":     {`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`, nil},
		"unset LogLevel":      {`[{"op":"unset","path":["ACARSProcessorSettings","LogLevel"]}]`, []string{"# quiet unless something breaks"}},
		"unset Timezone":      {`[{"op":"unset","path":["ACARSProcessorSettings","Timezone"]}]`, nil},
		"add RetentionDays":   {`[{"op":"set","path":["ACARSProcessorSettings","Database","RetentionDays"],"value":30}]`, nil},
		"unset the only one":  {`[{"op":"unset","path":["ACARSProcessorSettings","Database","Enabled"]}]`, nil},
		"unset the database":  {`[{"op":"unset","path":["ACARSProcessorSettings","Database"]}]`, []string{"# ColorOutput: false", "# Type: mariadb", "# ConnectionString: file:db.txt"}},
		"replace a block":     {`[{"op":"set","path":["ACARSProcessorSettings","Database"],"value":{"Enabled":true,"RetentionDays":3}}]`, nil},
		"add a block":         {`[{"op":"set","path":["ACARSProcessorSettings","ACARSHub","VDLM2","Host"],"value":"router.invalid"}]`, nil},
		"unset a port":        {`[{"op":"unset","path":["ACARSProcessorSettings","ACARSHub","ACARS","Port"]}]`, nil},
		"unset a feed":        {`[{"op":"unset","path":["ACARSProcessorSettings","ACARSHub","ACARS"]}]`, nil},
		"unset HasText":       {`[{"op":"unset","path":["Steps",0,"Filter","Builtin","HasText"]}]`, nil},
		"unset FromAircraft":  {`[{"op":"unset","path":["Steps",0,"Filter","Builtin","FromAircraft"]}]`, []string{"# Emergency: true"}},
		"add a list":          {`[{"op":"set","path":["Steps",0,"Filter","Builtin","Labels"],"value":["H1"]}]`, nil},
		"delete step 1":       {`[{"op":"deleteStep","index":0}]`, []string{"# Only messages with text.", "# Emergency: true"}},
		"delete step 2":       {`[{"op":"deleteStep","index":1}]`, []string{"# - Filter:", "#     Builtin:", "#       BelowDistanceMi: 100", "# ReferenceGeolocation: 40.1,-74.2"}},
		"delete the last":     {`[{"op":"deleteStep","index":2}]`, []string{"# The main channel.", "# FormatText: true", "# A heading, not a comment"}},
		"delete all steps":    {`[{"op":"deleteStep","index":0},{"op":"deleteStep","index":0},{"op":"deleteStep","index":0}]`, []string{"# Only messages with text.", "# Emergency: true", "# - Filter:", "#     Builtin:", "#       BelowDistanceMi: 100", "# ReferenceGeolocation: 40.1,-74.2", "# The main channel.", "# FormatText: true", "# A heading, not a comment"}},
		"move the first down": {`[{"op":"moveStep","from":0,"to":1}]`, nil},
		"move the last up":    {`[{"op":"moveStep","from":2,"to":0}]`, nil},
		"add a step last":     {`[{"op":"insertStep","index":3,"step":{"Send":{"Webhook":{"Method":"POST"}}}}]`, nil},
		"add a step first":    {`[{"op":"insertStep","index":0,"step":{"Filter":{"Builtin":{"HasText":true}}}}]`, nil},
		"change a template":   {`[{"op":"set","path":["Steps",2,"Send","Discord","MessageGoTemplate"],"value":"one\ntwo"}]`, []string{"# A heading, not a comment"}},
		"step 1 as YAML":      {`[{"op":"setStepYAML","index":0,"yaml":"# Only messages with text.\nFilter:\n  Builtin:\n    HasText: true\n    # Emergency: true\n"}]`, nil},
		"the last as YAML":    {step3("    # FormatText: true\n" + template), nil},
		// A comment line that the box showed and that is gone from it was taken out there.
		"a comment out": {step3(template), []string{"# FormatText: true"}},
		// What is above the step stays when nothing is sent in its place.
		"nothing above it": {`[{"op":"setStepYAML","index":0,"yaml":"Filter:\n  Builtin:\n    HasText: false\n    # Emergency: true\n"}]`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := config.ApplyOpsConfirmed([]byte(commentedConfig), nil, nil, opsOf(t, c.ops), t.TempDir(), true)
			if err != nil {
				t.Fatal(err)
			}
			if lost := lostComments(commentedConfig, string(got.Data)); !slices.Equal(lost, append([]string{}, c.lost...)) {
				t.Errorf("lost %q, not %q\n%s", lost, c.lost, got.Data)
			}
			if again := lostComments(string(got.Data), commentedConfig); len(again) > 0 {
				t.Errorf("written twice: %q\n%s", again, got.Data)
			}
		})
	}
}

// An entry with an alias in it is written anew alone, not the file.
func TestEntryWithAnAliasIsWrittenAlone(t *testing.T) {
	const text = "x-h: &h   {Name: A, Value: b}   # odd   spaces\nSteps:\n  - Send:\n      Webhook: {URL: 'https://hooks.invalid/a', Headers: [*h]}\n      # Discord: {}\n"
	got, err := config.ApplyOpsConfirmed([]byte(text), nil, nil, opsOf(t, `[{"op":"set","path":["Steps",0,"Send","Webhook","Method"],"value":"PUT"}]`), t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"x-h: &h   {Name: A, Value: b}   # odd   spaces\n", "[*h]", "\n      # Discord: {}\n", "Method: PUT"} {
		if !strings.Contains(string(got.Data), want) {
			t.Errorf("the draft lacks %q:\n%s", want, got.Data)
		}
	}
}

// The first setting saved into a file with no setting in it leaves its text.
func TestFirstSettingKeepsTheComments(t *testing.T) {
	commented := "# " + strings.ReplaceAll(strings.TrimSpace(commentedConfig), "\n", "\n# ") + "\n"
	for name, text := range map[string]string{
		"only comments":    commented,
		"after a marker":   "# top\n---\n# yaml-language-server: $schema=https://schema.invalid/x.json\n",
		"two empty blocks": "# my notes\nACARSProcessorSettings:\n  # LogLevel: debug\n  # Timezone: UTC\nSteps:\n  # - Filter:\n  #     Builtin: {HasText: true}\n# the end\n",
		"empty in braces":  "ACARSProcessorSettings: {}\n  # LogLevel: debug\nSteps: []\n  # - Filter: {}\n",
	} {
		for _, op := range []string{`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`, `[{"op":"insertStep","index":0,"step":{"Filter":{"Builtin":{"HasText":true}}}}]`} {
			got, err := config.ApplyOps([]byte(text), nil, nil, opsOf(t, op), t.TempDir())
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			if lost := lostComments(text, string(got.Data)); len(lost) > 0 {
				t.Errorf("%s: lost %q\n%s", name, lost, got.Data)
			}
		}
	}
}

// On the two short configs that ship, a changed setting loses no comment, and one that is unset
// loses those of the entry alone.
func TestEditKeepsTheCommentsOfTheExamples(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"config.yaml", "config_example.yaml"} {
		data, err := os.ReadFile("../../examples/" + name)
		if err != nil {
			t.Fatal(err)
		}
		running := strings.ReplaceAll(string(data), "\r\n", "\n")
		var paths [][]any
		var values []any
		var walk func(v any, path []any)
		walk = func(v any, path []any) {
			if len(path) > 0 && (path[0] != "Steps" || len(path) > 2) {
				paths, values = append(paths, slices.Clone(path)), append(values, v)
			}
			switch v := v.(type) {
			case map[string]any:
				for k, child := range v {
					walk(child, append(path, k))
				}
			case []any:
				for i, child := range v {
					walk(child, append(path, i))
				}
			}
		}
		walk(config.View(data, t.TempDir()).File, nil)
		tried := 0
		try := func(op config.Op, own bool) {
			got, err := config.ApplyOpsConfirmed(data, nil, nil, []config.Op{op}, t.TempDir(), true)
			if err != nil {
				t.Logf("%s: %s %v: %v", name, op.Op, op.Path, err)
				return
			}
			tried++
			lost := lostComments(running, strings.ReplaceAll(string(got.Data), "\r\n", "\n"))
			if own {
				lost = slices.DeleteFunc(lost, func(l string) bool { return ownComment(running, op.Path, l) })
			}
			if len(lost) > 0 {
				t.Errorf("%s: %s %v: lost %q", name, op.Op, op.Path, lost)
			}
		}
		for i, path := range paths {
			if _, isKey := path[len(path)-1].(string); isKey {
				try(config.Op{Op: "unset", Path: path}, true)
			}
			switch v := values[i].(type) {
			case string:
				try(config.Op{Op: "set", Path: path, Value: v + "x"}, false)
			case bool:
				try(config.Op{Op: "set", Path: path, Value: !v}, false)
			case []any:
				try(config.Op{Op: "set", Path: path, Value: append(slices.Clone(v), "x")}, false)
			}
		}
		if tried < len(paths) {
			t.Errorf("%s: %d edits of %d settings were made", name, tried, len(paths))
		}
	}
}

// ownComment tells whether the comment line is of the entry at path: above its key,
// or in it.
func ownComment(text string, path []any, comment string) bool {
	lines := strings.Split(text, "\n")
	key := fmt.Sprint(path[len(path)-1]) + ":"
	column := func(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }
	for i, l := range lines {
		bare := strings.TrimLeft(strings.TrimSpace(l), "- ")
		if !strings.HasPrefix(bare, key) {
			continue
		}
		at := strings.Index(l, key)
		for j := i - 1; j >= 0 && strings.HasPrefix(strings.TrimSpace(lines[j]), "#") && column(lines[j]) == at; j-- {
			if strings.TrimSpace(lines[j]) == comment {
				return true
			}
		}
		for j := i + 1; j < len(lines) && (strings.TrimSpace(lines[j]) == "" || column(lines[j]) > at); j++ {
			if strings.TrimSpace(lines[j]) == comment {
				return true
			}
		}
	}
	return false
}

// What is typed as a comment in the YAML of a step is saved wherever it stands, also after
// an empty line at the end, and when nothing else is left.
func TestStepYAMLKeepsEveryCommentTyped(t *testing.T) {
	const text = "Steps:\n  - Filter:\n      Builtin:\n        HasText: true\n\n  - Send:\n      Webhook:\n        Method: PUT\n"
	zero := 0
	for sent, want := range map[string]string{
		"# top\n\nFilter:\n  Builtin:\n    HasText: true\n\n# end\n\n# more\n": "  # top\n  - Filter:\n      Builtin:\n        HasText: true\n    # end\n\n    # more\n",
		"# Filter:\n#   Builtin:\n\n#     HasText: true\n":                     "  # Filter:\n  #   Builtin:\n  #     HasText: true\n  - {}\n",
	} {
		got, err := config.ApplyOps([]byte(text), nil, nil, []config.Op{{Op: "setStepYAML", Index: &zero, YAML: sent}}, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if want := "Steps:\n" + want + text[strings.Index(text, "\n  - Send"):]; string(got.Data) != want {
			t.Errorf("%q gives\n%s\nnot\n%s", sent, got.Data, want)
		}
	}
}
