package config_test

import (
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// asUTF16 is text as an editor or Windows PowerShell can save it, with the mark they put first.
func asUTF16(text string, order binary.AppendByteOrder) string {
	var out []byte
	for _, unit := range utf16.Encode([]rune("\ufeff" + text)) {
		out = order.AppendUint16(out, unit)
	}
	return string(out)
}

// What fills in the variables takes a NUL for the end of the text. A file that holds one
// is refused, whatever is before it, and the page does not say that its variables are what
// stands in the way.
func TestFileWithANULIsRefused(t *testing.T) {
	const text = "Steps:\n  - Filter: {Builtin: {HasText: true}}\n"
	for name, c := range map[string]struct{ text, line string }{
		"in the middle":         {text + "\x00  - Send: {Webhook: {URL: 'https://hooks.invalid/a'}}\n", "line 3: "},
		"in a value":            {"Steps:\n  - Filter: {Builtin: {Labels: [\"H\x001\"]}}\n", "line 2: "},
		"after what is no YAML": {"Steps: [\x00]\n", "line 1: "},
		"at the end":            {text + "\x00", "line 3: "},
		"nothing else":          {strings.Repeat("\x00", 4096), "line 1: "},
		"with a variable":       {"Steps:\n  - Filter: {Builtin: {Labels: ['${BAP_TEST_UNSET:-H1}']}}\n\x00\n", "line 3: "},
		"UTF-16, little endian": {asUTF16(text, binary.LittleEndian), "line 1: "},
		"UTF-16, big endian":    {asUTF16(text, binary.BigEndian), "line 1: "},
		"UTF-16 with no mark":   {asUTF16(text, binary.LittleEndian)[2:], "line 1: "},
	} {
		t.Run(name, func(t *testing.T) {
			for what, opts := range map[string]config.Options{"": {Name: "the file"}, "with the environment hidden": {Name: "the file", HideEnvironment: true}} {
				_, warnings, err := config.Parse([]byte(c.text), t.TempDir(), opts)
				if err == nil || !strings.HasPrefix(err.Error(), "unable to read the file: "+c.line+"it holds a NUL") || !strings.Contains(err.Error(), "UTF-8") || len(warnings) > 0 {
					t.Errorf("%s: %v, warnings %q", what, err, warnings)
				}
			}
			view := config.View([]byte(c.text), t.TempDir())
			if view.Unexpanded || view.Effective != nil || len(view.Steps) != 0 {
				t.Errorf("unexpanded %v, effective %v, steps %q", view.Unexpanded, view.Effective, view.Steps)
			}
			if problem := config.SyntaxProblem([]byte(c.text), "the file"); problem != "" {
				t.Errorf("said to be wrong otherwise: %s", problem)
			}
			set := config.Op{Op: "set", Path: []any{"ACARSProcessorSettings", "LogLevel"}, Value: "debug"}
			if _, err := config.ApplyOps([]byte(c.text), nil, nil, []config.Op{set}, t.TempDir()); err == nil || !strings.Contains(err.Error(), "it holds a NUL") {
				t.Errorf("an edit: %v", err)
			}
		})
	}
	// The mark of UTF-8 is no such thing.
	if loaded, _, err := config.Parse([]byte("\ufeff"+text), t.TempDir(), config.Options{}); err != nil || len(loaded.Config.Steps) != 1 {
		t.Errorf("with the mark of UTF-8: %d steps, %v", len(loaded.Config.Steps), err)
	}
}
