package config_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestWarnsOfUnknownFieldNames(t *testing.T) {
	p := core.ACARSProcessorPrefix
	c := config.Config{Steps: []config.ProcessingStep{{
		Filter:   filters.FilterStep{SelectedFields: []string{p + "MessageText", "Tar1090Annotator.NavModes", p + "SignalLeveldBm", p + "Typo1"}},
		Annotate: annotators.AnnotateStep{Tar1090: annotators.Tar1090Annotator{URL: "http://example.invalid", SelectedFields: []string{"Tar1090Annotator.Squawk", "Tar1090.Now"}}},
		Send: receivers.ReceiverStep{Discord: receivers.DiscordReceiver{
			URL:                     "http://example.invalid",
			EmbedColorFacetFields:   []string{p + "From", p + "Typo2"},
			EmbedColorGradientField: p + "Typo3",
		}},
	}}}
	c.ACARSProcessorSettings.ACARSHub.ACARS.SelectedFields = []string{p + "Label", p + "Typo4"}
	// The known names must not depend on what this config selects.
	testutil.UseConfig(t, c)
	got := strings.Join(config.StepWarnings(c), "\n")
	for _, want := range []string{"Typo1", "Tar1090.Now", "Typo2", "Typo3", "Typo4"} {
		if !strings.Contains(got, want) {
			t.Errorf("no warning for %s", want)
		}
	}
	for _, fine := range []string{"MessageText", "NavModes", "SignalLeveldBm", "Squawk", "From", "Label"} {
		if strings.Contains(got, `"`+p+fine+`"`) || strings.Contains(got, `"Tar1090Annotator.`+fine+`"`) {
			t.Errorf("warned of %s", fine)
		}
	}
}

func TestSchemaHintsDiscordFieldNames(t *testing.T) {
	var schema struct {
		Defs map[string]struct {
			Properties map[string]struct{ Examples []any }
		} `json:"$defs"`
	}
	if err := json.Unmarshal([]byte(testutil.ReadFile(t, testutil.Repo("schema.json"))), &schema); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"EmbedColorFacetFields", "EmbedColorGradientField"} {
		if len(schema.Defs["DiscordReceiver"].Properties[name].Examples) == 0 {
			t.Errorf("%s has no examples", name)
		}
	}
}

// A template that looks up a field no message can have prints "<no value>", so
// it is reported when the config loads.
func TestWarnsOfUnknownFieldNamesInTemplates(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for template, unknown := range map[string][]string{
		`{{ index . "ACARSProcessor.MessageText" }} {{ json (index $ "Tar1090Annotator.NavModes.[0]") }}`: nil,
		`{{ index . "ACARSProcessor.Typo1" }}`:                                                         {"ACARSProcessor.Typo1"},
		`{{ json (index $ "Typo2") | print }}`:                                                         {"Typo2"},
		`{{ if index . "Typo3" }}{{ else }}{{ index . "Typo4" }}{{ end }}`:                             {"Typo3", "Typo4"},
		`{{ with index . "Typo5" }}{{ index $ "Typo6" }}{{ end }}`:                                     {"Typo5", "Typo6"},
		`{{ .ACARSProcessor.TailCode }}`:                                                               {".ACARSProcessor.TailCode"},
		`{{ with index . "ACARSProcessor.TailCode" }}{{ .Anything }}{{ index . "x" }}{{ end }}`:        nil,
		`{{ block "b" . }}{{ index . "Typo7" }}{{ end }}`:                                              {"Typo7"},
		`{{ define "d" }}{{ .Typo8 }}{{ template "d" . }}{{ end }}{{ template "d" $ }}`:                {".Typo8"},
		`{{ define "d" }}{{ .Anything }}{{ end }}{{ template "d" index . "ACARSProcessor.TailCode" }}`: nil,
		`{{ define "d" }}{{ index . "Typo9" }}{{ end }}{{ template "d" index . "Typo10" }}`:            {"Typo10"},
	} {
		for receiver, send := range map[string]receivers.ReceiverStep{
			"Discord: MessageGoTemplate": {Discord: receivers.DiscordReceiver{URL: "http://example.invalid", MessageGoTemplate: template}},
			"Webhook: PayloadGoTemplate": {Webhook: receivers.WebHookReceiver{URL: "http://example.invalid", PayloadGoTemplate: template}},
			"Mastodon: PostGoTemplate":   {Mastodon: receivers.MastodonReceiver{Server: "http://example.invalid", AccessToken: "made-up", PostGoTemplate: template}},
		} {
			var got []string
			for _, warning := range config.StepWarnings(config.Config{Steps: []config.ProcessingStep{{Send: send}}}) {
				if _, name, ok := strings.Cut(warning, "step 1: "+receiver+": there is no field "); ok {
					got = append(got, strings.Trim(name, `"`))
				}
			}
			if strings.Join(got, " ") != strings.Join(unknown, " ") {
				t.Errorf("%s %s: warned of %q, want %q", receiver, template, got, unknown)
			}
		}
	}
}
