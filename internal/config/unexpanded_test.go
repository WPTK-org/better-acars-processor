package config_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// A file that is YAML only with its variables filled in runs, so the view says why
// there is nothing of it to show, and has what the program runs with.
func TestViewOfAFileThatNeedsItsVariables(t *testing.T) {
	t.Setenv("BAP_TEST_LABELS", "variable-one, H1")
	const text = "ACARSProcessorSettings:\n  MessageQueueSize: 7\nSteps:\n  - Filter: {Builtin: {Labels: [${BAP_TEST_LABELS}]}}\n  - Send: {Discord: {URL: 'https://hooks.invalid/literal-secret'}}\n"
	if _, _, err := load(t, text); err != nil {
		t.Fatalf("the program does not run it: %v", err)
	}
	view := config.View([]byte(text), t.TempDir())
	if !view.Unexpanded || len(view.Steps) != 0 || settingsOf(t, view)["MessageQueueSize"] != int64(7) {
		t.Errorf("unexpanded %v, steps %q, effective %v", view.Unexpanded, view.Steps, view.Effective)
	}
	all, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"literal-secret", "variable-one"} {
		if strings.Contains(string(all), secret) {
			t.Errorf("the view shows %q: %s", secret, all)
		}
	}

	op := config.Op{Op: "set", Path: []any{"ACARSProcessorSettings", "LogLevel"}, Value: "debug"}
	_, err = config.ApplyOps([]byte(text), nil, nil, []config.Op{op}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "it can only be read after its variables are filled in") || !strings.Contains(err.Error(), "put quotes around the values that hold a variable") {
		t.Errorf("error %v", err)
	}

	for name, other := range map[string]string{
		"quoted":   strings.Replace(text, "[${BAP_TEST_LABELS}]", "['${BAP_TEST_LABELS}']", 1),
		"not YAML": "Steps: [unclosed\n",
		"neither":  "Steps: [${BAP_TEST_LABELS}\n",
	} {
		if view := config.View([]byte(other), t.TempDir()); view.Unexpanded {
			t.Errorf("%s: said to need its variables", name)
		}
	}
}
