package config_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// warningsOf is what the check of a config warns about, one warning a line.
func warningsOf(t *testing.T, text string) string {
	t.Helper()
	_, warnings, err := config.Parse([]byte(text), t.TempDir(), config.Options{Name: "config.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(warnings, "\n")
}

// An old field name works, and the check says what it is called now and when it
// goes, wherever a config can name a field.
func TestWarnsOfOldFieldNames(t *testing.T) {
	const signal = "ACARSProcessor.SignalLeveldBm is now called ACARSProcessor.SignalLeveldB: the old name works until 4.0"
	for name, tc := range map[string]struct {
		text string
		want []string
	}{
		"selected": {
			`Steps: [{Filter: {Builtin: {HasText: true}, SelectedFields: [ACARSProcessor.SignalLeveldBm, Tar1090Annotator.GsFIXME]}}]`,
			[]string{"step 1: Filter.SelectedFields: " + signal, "Tar1090Annotator.GsFIXME is now called Tar1090Annotator.GroundSpeedKnots"},
		},
		"source": {
			`ACARSProcessorSettings: {ACARSHub: {ACARS: {SelectedFields: [ACARSProcessor.SignalLeveldBm]}}}`,
			[]string{"ACARSHub.ACARS.SelectedFields: " + signal},
		},
		"annotator": {
			`Steps: [{Annotate: {ADSB: {APIKey: made-up, SelectedFields: ["ADSBExchangeAnnotator.Aircraft.[0].NacAltitudeMCP"]}}}]`,
			[]string{"step 1: ADSB.SelectedFields: ADSBExchangeAnnotator.Aircraft.[0].NacAltitudeMCP is now called ADSBExchangeAnnotator.Aircraft.[0].NavAltitudeMCP"},
		},
		"template": {
			`Steps: [{Send: {Webhook: {URL: "http://example.invalid", PayloadGoTemplate: '{{ index . "ACARSProcessor.SignalLeveldBm" }}'}}}]`,
			[]string{"step 1: Webhook: PayloadGoTemplate: " + signal},
		},
		"color": {
			`Steps: [{Send: {Discord: {URL: "https://discord.com/api/webhooks/1/x", EmbedColorGradientField: ACARSProcessor.SignalLeveldBm}}}]`,
			[]string{"step 1: Discord.EmbedColorGradientField: " + signal},
		},
		"condition": {
			`Steps: [{Filter: {Builtin: {Fields: [{Field: ACARSProcessor.SignalLeveldBm, Op: gt, Value: "-20"}]}}}]`,
			[]string{"step 1: Builtin.Fields: " + signal},
		},
		"condition of Unless": {
			`Steps: [{Filter: {Builtin: {HasText: true}, Unless: {Fields: [{Field: ACARSProcessor.SignalLeveldBm, Op: gt, Value: "-20"}]}}}]`,
			[]string{"step 1: Unless.Fields: " + signal},
		},
		"expression": {
			`Steps: [{Filter: {Builtin: {Expression: 'fields["ACARSProcessor.SignalLeveldBm"] > -20'}}}]`,
			[]string{"step 1: Builtin.Expression: " + signal},
		},
		"twice in one setting": {
			`Steps: [{Filter: {Builtin: {
				Fields: [{Field: ACARSProcessor.SignalLeveldBm, Op: gt, Value: "-20"}, {Field: ACARSProcessor.SignalLeveldBm, Op: lt, Value: "-5"}],
				Expression: 'fields["ACARSProcessor.SignalLeveldBm"] > -20 and fields["ACARSProcessor.SignalLeveldBm"] < -5'}}},
				{Send: {Webhook: {URL: "http://example.invalid", PayloadGoTemplate: '{{ if index . "ACARSProcessor.SignalLeveldBm" }}{{ index . "ACARSProcessor.SignalLeveldBm" }}{{ end }}'}}}]`,
			[]string{"step 1: Builtin.Fields: " + signal, "step 1: Builtin.Expression: " + signal, "step 2: Webhook: PayloadGoTemplate: " + signal},
		},
	} {
		got := warningsOf(t, tc.text)
		for _, want := range tc.want {
			if strings.Count(got, want) != 1 {
				t.Errorf("%s: want once %q in\n%s", name, want, got)
			}
		}
		if strings.Contains(got, "there is no field") {
			t.Errorf("%s: a name that works is called unknown:\n%s", name, got)
		}
	}
	if got := warningsOf(t, `Steps: [{Filter: {Builtin: {Expression: 'fields["ACARSProcessor.Nope"] == "x"'}}}]`); !strings.Contains(got, `step 1: Builtin.Expression: there is no field "ACARSProcessor.Nope"`) {
		t.Errorf("an unknown field in an expression:\n%s", got)
	}
}

// From was "Tower" for a ground station and no message has that value now, so
// what looks for it is told.
func TestWarnsOfTower(t *testing.T) {
	const want = `ACARSProcessor.From is never "Tower" now: write "Ground station"`
	builtin := func(settings string) string { return `Steps: [{Filter: {Builtin: {` + settings + `}}}]` }
	webhook := func(template string) string {
		return `Steps: [{Send: {Webhook: {URL: "http://example.invalid", PayloadGoTemplate: '` + template + `'}}}]`
	}
	for text, place := range map[string]string{
		builtin(`Fields: [{Field: ACARSProcessor.From, Op: eq, Value: Tower}]`):                     "Builtin.Fields",
		builtin(`Fields: [{Field: ACARSProcessor.From, Op: in, Values: [Aircraft, Tower]}]`):        "Builtin.Fields",
		builtin(`Fields: [{Field: ACARSProcessor.From, Op: regex, Value: "(?i)^tower"}]`):           "Builtin.Fields",
		builtin(`Expression: 'From == "Tower"'`):                                                    "Builtin.Expression",
		builtin(`Expression: 'Label == "H1" and not ("Tower" == From)'`):                            "Builtin.Expression",
		builtin(`Expression: 'From in ["Tower", "x"]'`):                                             "Builtin.Expression",
		builtin(`Expression: 'fields["ACARSProcessor.From"] != "Tower"'`):                           "Builtin.Expression",
		`Steps: [{Filter: {Builtin: {HasText: true}, Unless: {Expression: 'From == "Tower"'}}}]`:    "Unless.Expression",
		webhook(`{{ if eq (index . "ACARSProcessor.From") "Tower" }}x{{ end }}`):                    "Webhook: PayloadGoTemplate",
		webhook(`{{ $from := index . "ACARSProcessor.From" }}{{ if eq $from "Tower" }}x{{ end }}`):  "Webhook: PayloadGoTemplate",
		webhook(`{{ with index . "ACARSProcessor.From" }}{{ if eq . "Tower" }}x{{ end }}{{ end }}`): "Webhook: PayloadGoTemplate",
		webhook("{{ if eq (index . `ACARSProcessor.From`) `Tower` }}x{{ end }}"):                    "Webhook: PayloadGoTemplate",
	} {
		if got := warningsOf(t, text); strings.Count(got, "step 1: "+place+": "+want) != 1 {
			t.Errorf("%s\nwarns\n%s", text, got)
		}
	}
	for _, text := range []string{
		builtin(`Fields: [{Field: ACARSProcessor.From, Op: eq, Value: Ground station}]`),
		builtin(`Fields: [{Field: ACARSProcessor.MessageText, Op: regex, Value: Tower}]`),
		builtin(`Expression: 'From == "Aircraft" and Text contains "Tower"'`),
		builtin(`Expression: 'From == "Ground station"'`),
		webhook(`Tower: {{ index . "ACARSProcessor.From" }}`),
		webhook(`{{ if eq (index . "ACARSProcessor.TailCode") "Tower" }}x{{ end }}`),
	} {
		if got := warningsOf(t, text); strings.Contains(got, "Tower") {
			t.Errorf("%s\nwarns\n%s", text, got)
		}
	}
}

// Every old setting says when it goes, in the schema as in the check.
func TestOldSettingsSayWhenTheyGo(t *testing.T) {
	until := "works until " + core.OldNamesUntil
	var walk func(node any)
	found := 0
	walk = func(node any) {
		switch node := node.(type) {
		case map[string]any:
			if node["x-deprecated"] == true {
				found++
				if text, _ := node["description"].(string); !strings.Contains(text, until) {
					t.Errorf("the schema does not say %q: %s", until, text)
				}
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, child := range node {
				walk(child)
			}
		}
	}
	var schema any
	if err := json.Unmarshal([]byte(testutil.ReadFile(t, testutil.Repo("schema.json"))), &schema); err != nil {
		t.Fatal(err)
	}
	walk(schema)
	if found != 5 {
		t.Errorf("%d old settings in the schema, want 5", found)
	}
	warnings := strings.Split(warningsOf(t, `
ACARSProcessorSettings: {ProfilingPort: 6060, HTTPServer: {Address: "127.0.0.1:8080"}}
Steps: [{Filter: {Builtin: {AboveSignaldBm: -20, BelowSignaldBm: -5, FromTower: true}}}]
`), "\n")
	for _, name := range []string{"ProfilingPort", "HTTPServer.Address", "AboveSignaldBm", "BelowSignaldBm", "FromTower"} {
		if !slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, name) && strings.Contains(w, until) }) {
			t.Errorf("no warning says that %s %s:\n%s", name, until, strings.Join(warnings, "\n"))
		}
	}
}
