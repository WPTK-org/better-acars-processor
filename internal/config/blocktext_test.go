package config_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// blockTexts are the ways a person may write a prompt or a template of several
// lines: what follows the key, and the lines under it without their indent.
var blockTexts = []struct{ name, head, body string }{
	{"folded paragraphs", ">", "First sentence that goes\non over two lines.\n\nSecond paragraph."},
	{"folded, indented list", ">", "Say yes to:\n  - turbulence\n  - diversions\nSay no to the rest."},
	{"folded-strip, indented list", ">-", "Say yes to:\n\n  - turbulence\n  - diversions\n\nSay no to the rest."},
	{"folded, indented JSON", ">-", "Answer with JSON:\n  {\"yes\": true}\nand nothing else."},
	{"folded, more indented at the end", ">", "one\n  two\n  three"},
	{"folded, first line blank", ">", "\ntext"},
	{"folded-keep", ">+", "text\n\n"},
	{"literal", "|", "Say yes to:\n  - turbulence\nSay no to the rest."},
	{"literal-keep", "|+", "one\ntwo\n\n"},
	{"literal, first line blank", "|", "\nsecond line"},
	{"literal, indented first line", "|2", "  indented start\nthen not"},
	{"literal, first line starts with a tab", "|2", "\tstart\nthen not"},
	{"literal, trailing spaces", "|", "one  \ntwo   \nthree"},
	{"literal, hash lines", "|", "# Role\nYou rate messages.\n# Rules"},
}

// withPrompt is a config with the text as a prompt, indented by w.
func withPrompt(head, body string, w int) string {
	s := func(n int) string { return strings.Repeat(" ", n*w) }
	head = strings.Replace(head, "2", fmt.Sprint(w), 1)
	lines := strings.Split(body, "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = s(3) + "  " + s(1) + l
		}
	}
	return "ACARSProcessorSettings:\n" + s(1) + "LogLevel: info   # loud\n\n# the steps\nSteps:\n" +
		s(1) + "- Filter:\n" + s(1) + "  " + s(1) + "LLM:\n" +
		s(3) + "  Model: m   # note\n\n" +
		s(3) + "  UserPrompt: " + head + "\n" + strings.Join(lines, "\n") + "\n" +
		s(3) + "  URL: http://127.0.0.1:11434/v1\n\n" +
		s(1) + "# second\n" + s(1) + "- Filter: {Builtin: {HasText: true}}\n"
}

// promptOf is the prompt of the first step as the program loads it.
func promptOf(t *testing.T, data []byte) string {
	t.Helper()
	loaded, _, err := config.Parse(data, t.TempDir(), config.Options{Sandbox: true})
	if err != nil || len(loaded.Config.Steps) == 0 {
		t.Fatalf("%v\n%s", err, data)
	}
	return loaded.Config.Steps[0].Filter.LLM.UserPrompt
}

const quieter = `[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`

// An edit elsewhere leaves a text of several lines alone, however it is written:
// the one line that is edited is the one line that changes.
func TestUnrelatedEditKeepsABlockText(t *testing.T) {
	for _, w := range []int{2, 4} {
		for _, c := range blockTexts {
			t.Run(fmt.Sprintf("%s, indent %d", c.name, w), func(t *testing.T) {
				text := withPrompt(c.head, c.body, w)
				got := edit(t, text, "", nil, quieter)
				if want := strings.Replace(text, "info", "debug", 1); string(got.Data) != want {
					t.Errorf("the edit changed more than its line:\n%s", got.Data)
				}
			})
		}
	}
}

// The YAML of a step, saved with one setting changed, holds the prompt it was
// served with.
func TestStepYAMLKeepsABlockText(t *testing.T) {
	for _, c := range blockTexts {
		t.Run(c.name, func(t *testing.T) {
			text := withPrompt(c.head, c.body, 2)
			want := promptOf(t, []byte(text))
			served := config.View([]byte(text), t.TempDir()).Steps[0]
			got := edit(t, text, "", nil, setYAML(strings.Replace(served, "Model: m", "Model: other", 1)))
			if now := promptOf(t, got.Data); now != want {
				t.Errorf("the prompt was %q and is %q\nserved:\n%s", want, now, served)
			}
		})
	}
}

// A text typed in the page is the text the program loads, also after a later
// edit elsewhere.
func TestTextFromThePageIsKept(t *testing.T) {
	t.Parallel()
	texts := []string{
		"one\ntwo", "one\ntwo\n\n", "\none", "\n\none\ntwo", "\n", "\n\n", " \n", "  one\n two\n", "\tone\ntwo", "\n\tone",
		"one\n\ttwo", "one  \ntwo ", "one\n  \ntwo", "# Role\nrate", "- a\n- b", "a: b\nc: d", "one\r\ntwo", "one\u0085two\nthree",
		"\u2028one", "one\u2028two\nthree", "one\n\n\n  two\n\nthree", "\ufeffone\ntwo", "--- a\nb", "...\nb", "no", "on", "~", "0123", "1:30",
	}
	bases := map[string]string{
		"block": withPrompt("|", "old", 2),
		"flow":  "ACARSProcessorSettings: {LogLevel: info}\nSteps: [{Filter: {LLM: {Model: m, UserPrompt: old, URL: 'http://127.0.0.1:11434/v1'}}}]\n",
		"crlf":  crlf(withPrompt("x", "", 2)),
	}
	for name, base := range bases {
		for _, text := range texts {
			value, _ := json.Marshal(text)
			first := edit(t, base, "", nil, `[{"op":"set","path":["Steps",0,"Filter","LLM","UserPrompt"],"value":`+string(value)+`}]`)
			if got := promptOf(t, first.Data); got != text {
				t.Errorf("%s: %q is loaded as %q", name, text, got)
			}
			second := edit(t, base, string(first.Data), first.Table, quieter)
			if got := promptOf(t, second.Data); got != text {
				t.Errorf("%s: %q is loaded as %q after an edit elsewhere", name, text, got)
			}
		}
	}
}

// A setting with nothing after it in { } is still nothing after an edit elsewhere.
func TestUnrelatedEditKeepsAnEmptyValue(t *testing.T) {
	const text = "ACARSProcessorSettings:\n  LogLevel: info\nSteps:\n  - Filter: {Builtin: {HasText: true}, LLM: }\n"
	got := edit(t, text, "", nil, quieter)
	if _, _, err := config.Parse(got.Data, t.TempDir(), config.Options{}); err != nil {
		t.Errorf("%v\n%s", err, got.Data)
	}
	// Also when the mapping itself is written anew.
	got = edit(t, text, "", nil, `[{"op":"set","path":["Steps",0,"Filter","Builtin","HasText"],"value":false}]`)
	if _, _, err := config.Parse(got.Data, t.TempDir(), config.Options{}); err != nil {
		t.Errorf("%v\n%s", err, got.Data)
	}
}
