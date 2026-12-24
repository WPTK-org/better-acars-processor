package config_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// No error of a config that is not YAML, or that the decoder cannot read, holds a
// value of it: the text can be a password that needs quotes.
func TestErrorsHoldNoValue(t *testing.T) {
	const step = "Steps:\n  - Send:\n      MQTT:\n        Broker: mqtt://b.invalid:1\n        Password: "
	for text, want := range map[string]string{
		step + "*Hunter2Secret\n":                                         "line 5: a text that starts with * needs quotes: without them it is an alias, and no anchor has its name",
		"# *Hunter2Secret\n" + step + "*Hunter2Secret # made up\n":        "line 6: a text that starts with * needs quotes",
		step + "{*Hunter2Secret : 1}\n":                                   "line 5: a text that starts with * needs quotes",
		step + "!!int Hunter2Secret\n":                                    "",
		step + "!!bool Hunter2Secret\n":                                   "",
		step + "{? [a] : Hunter2Secret}\n":                                "line 5: a key must be a name",
		step + "x\n        Colour: !!int Hunter2Secret\n":                 "a value",
		step + "x\n        Colour: {~: Hunter2Secret}\n":                  "line 6: a key must be a name",
		step + "x\n        Colour: {{ Hunter2Secret }}\n":                 "line 6: a key must be a name",
		step + "x\n        Retained: !!bool Hunter2Secret\n":              "a value",
		"Steps: [{Filter: {Builtin: {HasText: !!bool Hunter2Secret}}}]\n": "line 1: step 1: Filter.Builtin.HasText must be true or false",
	} {
		_, _, err := load(t, text)
		if err == nil && want != "" || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", text, err, want)
		}
		if err != nil && strings.Contains(err.Error(), "Hunter2") {
			t.Errorf("%s: error %v", text, err)
		}
		if got := config.SyntaxProblem([]byte(text), "config.yaml"); strings.Contains(got, "Hunter2") {
			t.Errorf("%s: problem %s", text, got)
		}
		_, err = config.ApplyOps([]byte(text), nil, nil, []config.Op{{Op: "set", Path: []any{"ACARSProcessorSettings", "LogLevel"}, Value: "info"}}, t.TempDir())
		if err != nil && strings.Contains(err.Error(), "Hunter2") {
			t.Errorf("%s: edit: %v", text, err)
		}
	}
	zero := 0
	_, err := config.ApplyOps([]byte("Steps: [{}]\n"), nil, nil, []config.Op{{Op: "setStepYAML", Index: &zero, YAML: "Send:\n  MQTT:\n    Password: *Hunter2Secret\n"}}, t.TempDir())
	if want := "op 0: line 3: a text that starts with * needs quotes: without them it is an alias, and no anchor has its name"; err == nil || err.Error() != want {
		t.Errorf("error %v, want %q", err, want)
	}
}
