package config_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// loadError loads contents and returns what stops the program, "" for nothing.
func loadError(t *testing.T, contents string) string {
	t.Helper()
	testutil.UseConfig(t, config.Config{})
	oldPath, oldRegexes := core.ConfigFilePath, core.CompiledRegexes
	t.Cleanup(func() { core.ConfigFilePath, core.CompiledRegexes = oldPath, oldRegexes })
	core.ConfigFilePath, core.CompiledRegexes = testutil.WriteConfig(t, contents), core.PrecompiledRegex{}
	if _, err := config.LoadConfig(); err != nil {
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
		c, _ := testutil.LoadWarnings(t, anchor+tc.settings)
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

const publicHook = "Webhook: {" + hook + ", Public: true, AllowUnredactedPublic: true}"
const plainHook = "Webhook: {" + hook + "}"

// The check and the decoder must agree on which key wins: each of these either
// stops the program or leaves the receiver public.
func TestPublicIsNeverQuietlyLost(t *testing.T) {
	for name, contents := range map[string]string{
		"twice in a receiver":  "Steps:\n  - Send:\n      Webhook: {" + hook + ", Public: false, AllowUnredactedPublic: true, Public: true}\n",
		"merge after receiver": "x-s: &s {" + plainHook + "}\nSteps:\n  - Send:\n      " + publicHook + "\n      <<: *s\n",
		"merge after Send":     "x-s: &s {Send: {" + plainHook + "}}\nSteps:\n  - Send:\n      " + publicHook + "\n    <<: *s\n",
		"receiver twice":       "Steps:\n  - Send:\n      " + publicHook + "\n      " + plainHook + "\n",
		"Steps twice":          "Steps:\n  - Send: {" + publicHook + "}\nSteps:\n  - Send: {" + plainHook + "}\n",
		"two merges":           "x-a: &a {" + publicHook + "}\nx-b: &b {" + plainHook + "}\nSteps:\n  - Send:\n      <<: *a\n      <<: *b\n",
		"merge list":           "x-a: &a {" + publicHook + "}\nx-b: &b {" + plainHook + "}\nSteps:\n  - Send:\n      <<: [*a, *b]\n",
		"nested merge":         "x-a: &a {" + publicHook + "}\nx-b: &b {<<: *a}\nSteps:\n  - Send:\n      <<: *b\n",
	} {
		if got := loadError(t, contents); got == "" && !config.Active.Steps[0].Send.Webhook.Public {
			t.Errorf("%s: loaded and not Public", name)
		}
	}
}

func TestKeyProblemsStopTheProgram(t *testing.T) {
	for name, tc := range map[string]struct{ contents, want string }{
		"duplicate key":    {"ACARSProcessorSettings: {LogLevel: info, LogLevel: warn}\n", "set twice"},
		"duplicate merge":  {"x-a: &a {LogLevel: info}\nACARSProcessorSettings:\n  <<: *a\n  <<: *a\n", "set twice"},
		"merge of a list":  {"ACARSProcessorSettings:\n  <<: [1]\n", "needs a mapping"},
		"quoted merge":     {"x-p: &p {Public: true}\nSteps:\n  - Send:\n      Webhook: {" + hook + ", \"<<\": *p}\n", "belongs under each receiver"},
		"Public empty":     {"Steps:\n  - Send:\n      Webhook:\n        URL: http://example.invalid/\n        PayloadGoTemplate: x\n        Public:\n", "has no value"},
		"Public null":      {"Steps:\n  - Send:\n      Webhook: {" + hook + ", Public: ~}\n", "has no value"},
		"Allow null":       {"Steps:\n  - Send:\n      Webhook: {" + hook + ", AllowUnredactedPublic: null}\n", "has no value"},
		"trailing space":   {"Steps:\n  - Send:\n      Webhook: {" + hook + ", \"Public \": true}\n", "space"},
		"leading space":    {"Steps:\n  - Send:\n      Webhook: {" + hook + ", \" allowunredactedpublic\": true}\n", "space"},
		"cannot be parsed": {"Steps: [\n", "cannot be checked"},
	} {
		if got := loadError(t, tc.contents); !strings.Contains(got, tc.want) {
			t.Errorf("%s: error %q lacks %q", name, got, tc.want)
		}
	}
}

func TestAllowWithoutPublicIsReported(t *testing.T) {
	_, warnings := testutil.LoadWarnings(t, "Steps:\n  - Send:\n      Webhook: {"+hook+", AllowUnredactedPublic: true}\n")
	if !testutil.Containing(warnings, "AllowUnredactedPublic does nothing without Public: true") {
		t.Errorf("warnings %q", warnings)
	}
	_, warnings = testutil.LoadWarnings(t, "Steps:\n  - Send: {"+publicHook+"}\n")
	if testutil.Containing(warnings, "does nothing without") {
		t.Errorf("warnings %q", warnings)
	}
}

// Resolving a merge changes nothing else about how values are read.
func TestMergedValuesReadAsWritten(t *testing.T) {
	read := func(contents string) string {
		c, _ := testutil.LoadWarnings(t, contents)
		out, err := json.Marshal(c.ACARSProcessorSettings)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	for name, settings := range map[string]string{
		"block": `
  ColorOutput: yes
  LogLevel: warn # a comment
  MessageQueueSize: 0x10
  Timezone:
  ReferenceDataDirectory: "null"
  AllowedPrivateAddresses: [10.0.0.1, 'yes']
  ACARSHub:
    ACARS: {Host: two
      words, Port: 1_000}
    VDLM2:
      Host: |
        block
`,
		"literal after a blank line": "\n  ReferenceDataDirectory: |\n\n    text\n",
		"folded after a blank line":  "\n  ReferenceDataDirectory: >\n\n    text\n",
		"folded, more indented":      "\n  ReferenceDataDirectory: >\n    one\n      two\n    three\n",
		"kept line ends":             "\n  ReferenceDataDirectory: |+\n    text\n\n\n  LogLevel: info\n",
		"flow":                       " {LogLevel: warn, ColorOutput: , Timezone: , AllowedPrivateAddresses: [a, ~], ACARSHub: {Intake: {DropLabels: }}}\n",
		"flow, block":                "\n  ACARSHub: {Intake: {DropLabels: , KeepXID: }}\n",
	} {
		written := read("ACARSProcessorSettings:" + settings)
		merged := read("x-s: &s" + settings + "ACARSProcessorSettings:\n  <<: *s\n")
		if written != merged {
			t.Errorf("%s: written:\n%s\nmerged:\n%s", name, written, merged)
		}
	}
}

// The decoder reads a binary key as the text it encodes, and only the first
// document of a file.
func TestHiddenKeysStopTheProgram(t *testing.T) {
	step := "Steps:\n  - Send:\n      " + plainHook + "\n"
	for name, tc := range map[string]struct{ contents, want string }{
		"binary key":      {"Steps:\n  - Send:\n      Webhook: {" + hook + ", Public: true, AllowUnredactedPublic: true, !!binary UHVibGlj: false}\n", "tagged !!binary"},
		"binary merged":   {"x-a: &a {!!binary UHVibGlj: false}\nSteps:\n  - Send:\n      Webhook: {<<: *a, " + hook + "}\n", "tagged !!binary"},
		"own tag":         {"!mine Steps: []\n", "tagged !mine"},
		"second document": {step + "---\nPublic: true\n", "second YAML document"},
		"third document":  {step + "---\n---\nPublic: true\n", "second YAML document"},
		"first is empty":  {"---\n---\n" + step, "second YAML document"},
	} {
		if got := loadError(t, tc.contents); !strings.Contains(got, tc.want) {
			t.Errorf("%s: error %q lacks %q", name, got, tc.want)
		}
	}
	for name, contents := range map[string]string{
		"leading ---":       "---\n" + step,
		"trailing ---":      step + "---\n",
		"trailing comment":  step + "---\n# nothing\n",
		"end of document":   step + "...\n",
		"other scalar keys": "x-a: {1: a, true: b, 2.5: c, !!str f: g}\n" + step,
	} {
		if got := loadError(t, contents); got != "" {
			t.Errorf("%s: %s", name, got)
		}
	}
}
