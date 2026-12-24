package app_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// the draft check's verdict is that of the real environment, and its words are
// only those that do not depend on it.

func draftCheck(t *testing.T, text string) (lines []string, exit int) {
	t.Helper()
	return app.CheckDraftBytes([]byte(text), t.TempDir(), "config.draft.yaml")
}

// A number that a variable gives is a number: the config loads, and the check
// says nothing of the setting.
func TestDraftCheckReadsANumberFromTheEnvironment(t *testing.T) {
	t.Setenv("BAP_TEST_PORT", "8081")
	lines, exit := draftCheck(t, "ACARSProcessorSettings:\n  ACARSHub:\n    ACARS:\n      Host: h\n      Port: ${BAP_TEST_PORT}\nSteps: []\n")
	if exit != 0 {
		t.Errorf("exit %d: %q", exit, lines)
	}
	for _, line := range lines {
		if strings.Contains(line, "Port") || strings.Contains(line, "8081") || strings.Contains(line, "environment") {
			t.Errorf("a line about the setting: %s", line)
		}
	}
	if !strings.HasSuffix(lines[len(lines)-1], "can be used") {
		t.Errorf("lines %q", lines)
	}
}

// A value from the environment that the config cannot use is refused with a line
// that names the setting and holds nothing of the value.
func TestDraftCheckNeverHoldsTheEnvironment(t *testing.T) {
	for name, tc := range map[string]struct{ ref, value string }{
		"plain":     {"${BAP_TEST_TZ}", "Nowhere/None"},
		"substring": {"${BAP_TEST_TZ:1}", "XNowhere/None"},
		"lower":     {"${BAP_TEST_TZ,,}", "NoWhere/None"},
		"default":   {"${BAP_TEST_TZ:-Elsewhere/None}", "Nowhere/None"},
		"backslash": {"${BAP_TEST_TZ}", `Now\here/"None"`},
		"newline":   {"${BAP_TEST_TZ}", "Nowhere/None\nsecondline"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("BAP_TEST_TZ", tc.value)
			lines, exit := draftCheck(t, "ACARSProcessorSettings:\n  Timezone: \""+tc.ref+"\"\nSteps: []\n")
			if exit == 0 {
				t.Fatalf("a time zone that is not one is accepted: %q", lines)
			}
			all := strings.Join(lines, "\n")
			for _, leak := range []string{"Nowhere", "NoWhere", "None", "secondline", `Now\\here`, "Elsewhere"} {
				if strings.Contains(all, leak) {
					t.Errorf("the check holds %q: %q", leak, lines)
				}
			}
			if !strings.Contains(all, "Timezone") || !strings.Contains(all, "read from the environment or a file was refused") {
				t.Errorf("no line names the setting: %q", lines)
			}
			refused := 0
			for _, line := range lines {
				if strings.Contains(line, "was refused") {
					refused++
				}
			}
			if refused != 1 {
				t.Errorf("%d lines say that a value was refused: %q", refused, lines)
			}
		})
	}
}

// A setting that is not from the environment is checked and shown as before, and
// the one that is can be named in the line beside it.
func TestDraftCheckShowsWhatDoesNotDependOnTheEnvironment(t *testing.T) {
	t.Setenv("BAP_TEST_TZ", "Nowhere/None")
	lines, exit := draftCheck(t, "ACARSProcessorSettings:\n  Timezone: ${BAP_TEST_TZ}\n  LogLevel: loud\nSteps:\n  - Send:\n      Webhook: {URL: '${BAP_TEST_TZ}'}\n")
	if exit == 0 {
		t.Fatal("accepted")
	}
	all := strings.Join(lines, "\n")
	if !strings.Contains(all, "LogLevel") || strings.Contains(all, "Nowhere") {
		t.Errorf("lines %q", lines)
	}
	if !strings.Contains(all, "Timezone, Steps 1 Send Webhook URL.") {
		t.Errorf("the settings are not named: %q", lines)
	}
}

// A draft that is damaged, as a power cut can leave it, says so and nothing else: what is
// before the damage can be no YAML on its own.
func TestDraftCheckOfADamagedFile(t *testing.T) {
	lines, exit := draftCheck(t, "Steps:\n  - Filter: {Builtin: \x00\x00\x00")
	if exit != config.ExitConfig || len(lines) != 1 || !strings.HasPrefix(lines[0], "error: unable to read config.draft.yaml: line 2: it holds a NUL character") {
		t.Errorf("exit %d, lines %q", exit, lines)
	}
}

// A warning is shown when it is the same without the environment; one that is not is one line.
func TestDraftCheckWarnings(t *testing.T) {
	lines, exit := draftCheck(t, "ACARSProcessorSettings:\n  LogLevel: ${BAP_TEST_NOT_SET}\nSteps: []\n")
	all := strings.Join(lines, "\n")
	if !strings.Contains(all, "${BAP_TEST_NOT_SET} is not set") {
		t.Errorf("exit %d: the warning about a variable that is not set is gone: %q", exit, lines)
	}
}

// A reference that can change the shape of the text, as one with an operator or
// one that names an alias does, is not replaced by its name for the words of a
// syntax problem: the config reads fine, and the check gives its own value-free lines.
func TestDraftCheckDoesNotCallValidYAMLInvalid(t *testing.T) {
	t.Setenv("BAP_TEST_ANCHOR", "anch")
	t.Setenv("BAP_TEST_EMPTY", "")
	for name, text := range map[string]string{
		"an alias built from a variable":                  "base: &anch []\nACARSProcessorSettings: {LogLevel: loud}\nSteps: *${BAP_TEST_ANCHOR}\n",
		"an operator on a variable that is set but empty": "ACARSProcessorSettings: {LogLevel: loud}\nSteps: []\nk: \"a\"${BAP_TEST_EMPTY:-}\n",
		"a variable that is set but empty":                "ACARSProcessorSettings: {LogLevel: loud}\nSteps: []\nk: \"a\"${BAP_TEST_EMPTY}\n",
	} {
		t.Run(name, func(t *testing.T) {
			lines, exit := draftCheck(t, text)
			all := strings.Join(lines, "\n")
			if exit == 0 || strings.Contains(all, "not valid YAML") || !strings.Contains(all, "was refused") {
				t.Errorf("exit %d, lines %q", exit, lines)
			}
		})
	}
}
