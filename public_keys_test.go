package main

import (
	"strings"
	"testing"
)

// loadError loads contents and returns what stops the program, "" for nothing.
func loadError(t *testing.T, contents string) string {
	t.Helper()
	useConfig(t, Config{})
	oldPath, oldRegexes := configFilePath, CompiledRegexes
	t.Cleanup(func() { configFilePath, CompiledRegexes = oldPath, oldRegexes })
	configFilePath, CompiledRegexes = writeConfig(t, contents), PrecompiledRegex{}
	if _, err := LoadConfig(); err != nil {
		return err.Error()
	}
	return ""
}

const hook = "URL: \"http://example.invalid/\", PayloadGoTemplate: x"

// A Public key that does nothing would leave a public feed treated as private.
func TestPublicInTheWrongPlaceStopsTheProgram(t *testing.T) {
	step := "Steps:\n  - Send:\n      Webhook: {" + hook + "}\n"
	for name, contents := range map[string]string{
		"top level":        "Public: true\n" + step,
		"any value":        "Public: false\n" + step,
		"any case":         "allowunredactedpublic: x\n" + step,
		"step":             "Steps:\n  - Public: true\n    Send: {Webhook: {" + hook + "}}\n",
		"Send":             "Steps:\n  - Send:\n      Public: true\n      Webhook: {" + hook + "}\n",
		"filter":           "Steps:\n  - Filter: {Builtin: {HasText: true, Public: true}}\n",
		"annotator":        "Steps:\n  - Annotate: {Airline: {Enabled: true, PUBLIC: true}}\n",
		"list item":        "Steps:\n  - Send:\n      Webhook: {" + hook + ", Headers: [{Name: a, Value: b, Public: true}]}\n",
		"unknown in step":  "Steps:\n  - Sned: {Webhook: {Public: true}}\n",
		"unknown in hook":  "Steps:\n  - Send:\n      Webhook: {" + hook + ", Options: {Public: true}}\n",
		"under a setting":  "Steps:\n  - Send:\n      Webhook: {" + hook + ", Public: {Public: true}}\n",
		"other case too":   "Steps:\n  - Send:\n      Webhook: {" + hook + ", Public: false, public: true}\n",
		"ignored block":    "Steps:\n  - Send:\n      Webhook: {" + hook + "}\n      webhook: {Public: true}\n",
		"anchor, not x-":   "d: &d {Public: true}\nSteps:\n  - Send:\n      Webhook: {<<: *d, " + hook + "}\n",
		"merged elsewhere": "x-d: &d {Public: true}\nSteps:\n  - <<: *d\n    Send: {Webhook: {" + hook + "}}\n",
	} {
		got := loadError(t, contents)
		if !strings.Contains(got, "belongs under each receiver") {
			t.Errorf("%s: error %q", name, got)
		}
	}
}

// Every one is reported, with the other problems.
func TestMisplacedPublicIsReportedWithOtherProblems(t *testing.T) {
	got := loadError(t, "ACARSProcessorSettings: {LogLevel: loud}\nPublic: true\nSteps:\n  - Public: true\n")
	for _, want := range []string{"line 2: Public", "line 4: Steps[0].Public", "LogLevel"} {
		if !strings.Contains(got, want) {
			t.Errorf("error %q lacks %q", got, want)
		}
	}
	got = loadError(t, "Public: true\nSteps: 3\n")
	if !strings.Contains(got, "belongs under each receiver") {
		t.Errorf("with a config that cannot be decoded: %q", got)
	}
}

// Anchors under a top-level x- key can be shared by receivers, and a receiver's
// own setting wins over the merged one, wherever the merge is written.
func TestPublicMergedFromAnAnchor(t *testing.T) {
	anchor := "x-public: &p {Public: true, AllowUnredactedPublic: true}\nSteps:\n  - Send:\n      Webhook:\n"
	body := "        URL: http://example.invalid/\n        PayloadGoTemplate: x\n"
	for name, tc := range map[string]struct {
		settings string
		public   bool
	}{
		"merged":             {"        <<: *p\n" + body, true},
		"a list":             {"        <<: [*p]\n" + body, true},
		"own after merge":    {"        <<: *p\n        Public: false\n" + body, false},
		"own before merge":   {"        Public: false\n        <<: *p\n" + body, false},
		"anchor in receiver": {body + "    Filter: {Builtin: {HasText: true}}\n", false},
	} {
		c, _ := loadWarnings(t, anchor+tc.settings)
		if got := c.Steps[0].Send.Webhook.Public; got != tc.public {
			t.Errorf("%s: Public = %t", name, got)
		}
	}
}

// Keys that cannot be checked stop the program.
func TestTooManyAliasesStopTheProgram(t *testing.T) {
	list := func(item string, n int) string {
		return "[" + strings.TrimSuffix(strings.Repeat(item+", ", n), ", ") + "]"
	}
	// More than the check expands, and still few enough aliases to decode.
	contents := "x-a: &a " + list("1", 5000) + "\nx-b: " + list("*a", 25) + "\n"
	if got := loadError(t, contents+"Steps: []\n"); !strings.Contains(got, "too many values") {
		t.Errorf("error %q", got)
	}
}
