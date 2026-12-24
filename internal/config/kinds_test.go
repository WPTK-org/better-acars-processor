package config_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"sigs.k8s.io/yaml"
)

// load reads text as the program does, with no secret file opened.
func load(t *testing.T, text string) (config.Config, []string, error) {
	t.Helper()
	loaded, warnings, err := config.Parse([]byte(text), t.TempDir(), config.Options{Name: "config.yaml", Sandbox: true})
	return loaded.Config, warnings, err
}

// fileOf is what a page is shown of the settings of text, as JSON.
func fileOf(t *testing.T, text string) string {
	t.Helper()
	out, err := json.Marshal(config.View([]byte(text), t.TempDir()).File)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// A text setting is given what is written, with quotes or without, and the page
// shows the same.
func TestUnquotedTextIsReadAsWritten(t *testing.T) {
	for _, word := range []string{"00", "07", "0123", "012345678901", "123456789012345678901234", "1_000", "1.50", "0x1F", "1e3", "NO", "no", "ON", "y", "true", "True", ".inf", "10", "H1", "2026-01-02"} {
		text := `ACARSProcessorSettings:
  ACARSHub: {ACARS: {Host: ` + word + `}}
Steps:
  - Filter:
      Builtin:
        Labels: [` + word + `]
    Annotate:
      Airline:
        Codes:
          ` + word + `: ` + word + `
`
		c, _, _ := load(t, text)
		if got := c.ACARSProcessorSettings.ACARSHub.ACARS.Host; got != word {
			t.Errorf("%s: Host is %q", word, got)
		}
		if got := c.Steps[0].Filter.Builtin.Labels; !reflect.DeepEqual(got, []string{word}) {
			t.Errorf("%s: Labels are %q", word, got)
		}
		if got := c.Steps[0].Annotate.Airline.Codes; !reflect.DeepEqual(got, map[string]string{word: word}) {
			t.Errorf("%s: Codes are %q", word, got)
		}
		shown := fileOf(t, text)
		for _, want := range []string{`"Host":"` + word + `"`, `"Labels":["` + word + `"]`, `"Codes":{"` + word + `":"` + word + `"}`} {
			if !strings.Contains(shown, want) {
				t.Errorf("%s: the page is shown %s, without %s", word, shown, want)
			}
		}
	}
}

// What a setting holds that is not text is what the decoder makes of it.
func TestNumbersAndSwitchesAreReadAsBefore(t *testing.T) {
	for _, word := range []string{"yes", "Yes", "YES", "y", "Y", "on", "On", "ON", "no", "No", "NO", "n", "N", "off", "Off", "OFF", "true", "True", "TRUE", "false", "False", "FALSE", "null", "~", "tRue", "1", "'true'", "!!bool yes", "[true]"} {
		sameAsDecoder(t, "Steps: [{Filter: {Builtin: {HasText: "+word+"}}}]\n")
	}
	for _, word := range []string{"5", "05", "0x10", "0o17", "0b11", "1_000", "10.0", "1e3", "1.5", "-1", "+3", "99999999999999999999", "1e30", ".inf", ".nan", "null", "'5'", "five", "!!int 5", "!!float 5", "{a: 1}"} {
		sameAsDecoder(t, "ACARSProcessorSettings: {MessageQueueSize: "+word+"}\n")
		sameAsDecoder(t, "Steps: [{Filter: {Builtin: {AboveDistanceNm: "+word+"}}}]\n")
	}
}

func sameAsDecoder(t *testing.T, text string) {
	t.Helper()
	var want config.Config
	failed := yaml.Unmarshal([]byte(text), &want) != nil
	got, _, err := load(t, text)
	refused := err != nil && strings.Contains(err.Error(), "must be")
	if refused != failed {
		t.Errorf("%s the decoder fails: %v, the loader says %v", text, failed, err)
	}
	if failed {
		return
	}
	if a, b := got.ACARSProcessorSettings.MessageQueueSize, want.ACARSProcessorSettings.MessageQueueSize; b != 0 && a != b {
		t.Errorf("%s MessageQueueSize is %d, not %d", text, a, b)
	}
	if len(want.Steps) != 0 && !reflect.DeepEqual(got.Steps[0].Filter.Builtin, want.Steps[0].Filter.Builtin) {
		t.Errorf("%s the filter is %+v, not %+v", text, got.Steps[0].Filter.Builtin, want.Steps[0].Filter.Builtin)
	}
}

// A switch in the words of YAML 1.1, and a whole number with a point, are shown
// as what they are, and the YAML of the step as it is written.
func TestTheViewReadsValuesAsTheLoader(t *testing.T) {
	text := "Steps:\n  - Filter:\n      Builtin:\n        HasText: no\n        Invert: Yes\n      LLM:\n        Timeout: 10.0\n"
	if got := fileOf(t, text); got != `{"Steps":[{"Filter":{"Builtin":{"HasText":false,"Invert":true},"LLM":{"Timeout":10}}}]}` {
		t.Errorf("the page is shown %s", got)
	}
	step := config.View([]byte(text), t.TempDir()).Steps[0]
	for _, want := range []string{"HasText: no", "Invert: Yes", "Timeout: 10.0"} {
		if !strings.Contains(step, want) {
			t.Errorf("the YAML of the step lacks %q:\n%s", want, step)
		}
	}
	// A value the setting cannot hold can be a secret in the wrong place.
	if got := fileOf(t, "Steps: [{Filter: {Builtin: {HasText: made-up-key}}}]\n"); strings.Contains(got, "made-up-key") {
		t.Errorf("the page is shown %s", got)
	}
}

// The same value written in another way is no change.
func TestChangesReadValuesAsTheLoader(t *testing.T) {
	running := "Steps: [{Filter: {Builtin: {HasText: no, Labels: [00]}}}]\n"
	draft := "Steps: [{Filter: {Builtin: {HasText: true, Labels: ['00', '07']}}}]\n"
	out, err := json.Marshal(config.Changes([]byte(running), []byte(draft), config.NewStepTable(1, nil)))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"path":["Steps",0,"Filter","Builtin","HasText"],"stepId":"s1","from":false,"to":true,"kind":"set"},{"path":["Steps",0,"Filter","Builtin","Labels",1],"stepId":"s1","from":null,"to":"07","kind":"itemAdded"}]`
	if string(out) != want {
		t.Errorf("changes %s, want %s", out, want)
	}
}

// A value of the wrong kind is named with its line, its step as people count
// them, and what is wanted; never with what it holds.
func TestWrongKindSaysWhereAndWhat(t *testing.T) {
	for text, want := range map[string]string{
		"ACARSProcessorSettings:\n  MessageQueueSize: SECRET\n":                  "line 2: ACARSProcessorSettings.MessageQueueSize must be a whole number",
		"ACARSProcessorSettings:\n  MessageQueueSize: '5'\n":                     "line 2: ACARSProcessorSettings.MessageQueueSize must be a whole number, without quotes",
		"ACARSProcessorSettings:\n  MessageQueueSize: 1.5\n":                     "line 2: ACARSProcessorSettings.MessageQueueSize must be a whole number",
		"ACARSProcessorSettings:\n  MessageQueueSize: 99999999999999999999\n":    "line 2: ACARSProcessorSettings.MessageQueueSize must be a smaller number",
		"ACARSProcessorSettings:\n  Database:\n    Enabled: 'true'\n":            "line 3: ACARSProcessorSettings.Database.Enabled must be true or false, without quotes",
		"ACARSProcessorSettings:\n  Database: SECRET\n":                          "line 2: ACARSProcessorSettings.Database must be settings, each written as NAME: value",
		"Steps:\n  - {}\n  - Filter: {Builtin: {Labels: SECRET}}\n":              "line 3: step 2: Filter.Builtin.Labels must be a list, such as [H1]",
		"Steps:\n  - Filter: {Builtin: {Frequency: SECRET}}\n":                   "line 2: step 1: Filter.Builtin.Frequency must be a number",
		"Steps:\n  - Send: {MQTT: {Password: [SECRET]}}\n":                       "line 2: step 1: Send.MQTT.Password must be text: put quotes around it",
		"Steps:\n  - Send:\n      Webhook:\n        Headers: SECRET\n":           "line 4: step 1: Send.Webhook.Headers must be a list, with a - before each entry",
		"Steps:\n  - Filter: {Builtin: {RequireAllTerms: [LAV, {a: SECRET}]}}\n": "line 2: step 1: Filter.Builtin.RequireAllTerms[1] must be text: put quotes around it",
		"Steps:\n  - Annotate: {Airline: {Codes: SECRET}}\n":                     "line 2: step 1: Annotate.Airline.Codes must be names with a value, each written as NAME: value",
		"Steps:\n  - SECRET\n":            "line 2: step 1 must be settings, each written as NAME: value",
		"Steps:\n  Filter: {}\n":          "line 2: Steps must be a list, with a - before each entry",
		"# made up\n- SECRET\n- SECRET\n": "unable to read config.yaml: line 2: it must be settings, each written as NAME: value",
		"SECRET\n":                        "unable to read config.yaml: line 1: it must be settings, each written as NAME: value",
	} {
		_, warnings, err := load(t, text)
		if err == nil || !strings.Contains(err.Error()+"\n", want+"\n") {
			t.Errorf("%s: error %v, want %q", text, err, want)
			continue
		}
		if strings.Contains(err.Error(), "SECRET") || strings.Count(err.Error(), "must be") != 1 {
			t.Errorf("%s: error %v", text, err)
		}
		// With a value left out, what a step lacks cannot be told.
		if len(warnings) != 0 {
			t.Errorf("%s: warnings %q", text, warnings)
		}
	}
}

// Text that is not YAML is reported once, with the line the fault is on.
func TestSyntaxIsReportedOnceWithItsLine(t *testing.T) {
	steps := "Steps:\n" + strings.Repeat("  - Filter: {Builtin: {HasText: true}}\n", 10)
	for text, want := range map[string]string{
		"ACARSProcessorSettings:\n  Database:\n    Enabled: true\n   Type: sqlite\n": "line 4: did not find expected key",
		steps + " - Filter: {}\n":                "line 12: did not find expected key",
		steps + "  - Filter: {Builtin: {}\n":     "line 13: did not find expected ',' or '}'",
		steps + "  - Filter\n    Send: {}\n":     "line 13: mapping values are not allowed in this context",
		"Steps:\n\t- Filter: {}\n":               "line 2: found character that cannot start any token",
		"LogLevel: debug\nTimezone\nSteps: []\n": "line 2: could not find expected ':'",
	} {
		_, _, err := load(t, text)
		if err == nil || err.Error() != "unable to read config.yaml: yaml: "+want {
			t.Errorf("%s: error %v, want %q", text, err, want)
		}
	}
	zero := 0
	_, err := config.ApplyOps([]byte("Steps: [{}]\n"), nil, nil, []config.Op{{Op: "setStepYAML", Index: &zero, YAML: "Filter:\n  Builtin:\n    HasText: true\n   Invert: true\n"}}, t.TempDir())
	if want := "op 0: line 4: did not find expected key"; err == nil || err.Error() != want {
		t.Errorf("error %v, want %q", err, want)
	}
}

// A step that the page is served with !kept, for a key no setting has or a value
// its setting cannot hold, is saved with what is there.
func TestStepWithWhatIsNotUnderstoodIsSaved(t *testing.T) {
	running := `Steps:
  - Send:
      Discord:
        URL: https://discord.com/api/webhooks/1/made-up
        Embed: yes
        Colour: blue
        Delay: [30s]
`
	served := config.View([]byte(running), t.TempDir()).Steps[0]
	if !strings.Contains(served, "Colour: !kept") || !strings.Contains(served, "Embed: yes") {
		t.Fatalf("served:\n%s", served)
	}
	zero := 0
	got, err := config.ApplyOps([]byte(running), nil, nil, []config.Op{{Op: "setStepYAML", Index: &zero, YAML: served + "        Color: 5\n"}}, t.TempDir())
	if err != nil {
		t.Fatalf("%v\n%s", err, served)
	}
	for _, want := range []string{"webhooks/1/made-up", "Embed: yes", "Colour: blue", "Delay: [30s]"} {
		if !strings.Contains(string(got.Data), want) {
			t.Errorf("the draft lacks %q:\n%s", want, got.Data)
		}
	}
}
