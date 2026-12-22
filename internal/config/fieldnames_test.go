package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWarnsOfUnknownFieldNames(t *testing.T) {
	p := ACARSProcessorPrefix
	c := Config{Steps: []ProcessingStep{{
		Filter:   FilterStep{SelectedFields: []string{p + "MessageText", "Tar1090Annotator.NavModes", p + "SignalLeveldBm", p + "Typo1"}},
		Annotate: AnnotateStep{Tar1090: Tar1090Annotator{URL: "http://example.invalid", SelectedFields: []string{"Tar1090Annotator.Squawk", "Tar1090.Now"}}},
		Send: ReceiverStep{Discord: DiscordReceiver{
			URL:                     "http://example.invalid",
			EmbedColorFacetFields:   []string{p + "From", p + "Typo2"},
			EmbedColorGradientField: p + "Typo3",
		}},
	}}}
	c.ACARSProcessorSettings.ACARSHub.ACARS.SelectedFields = []string{p + "Label", p + "Typo4"}
	// The known names must not depend on what this config selects.
	useConfig(t, c)
	got := strings.Join(stepWarnings(c), "\n")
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
	if err := json.Unmarshal([]byte(readFile(t, "schema.json")), &schema); err != nil {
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
	useConfig(t, Config{})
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
		for receiver, send := range map[string]ReceiverStep{
			"Discord: MessageGoTemplate": {Discord: DiscordReceiver{URL: "http://example.invalid", MessageGoTemplate: template}},
			"Webhook: PayloadGoTemplate": {Webhook: WebHookReceiver{URL: "http://example.invalid", PayloadGoTemplate: template}},
			"Mastodon: PostGoTemplate":   {Mastodon: MastodonReceiver{Server: "http://example.invalid", AccessToken: "made-up", PostGoTemplate: template}},
		} {
			var got []string
			for _, warning := range stepWarnings(Config{Steps: []ProcessingStep{{Send: send}}}) {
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
