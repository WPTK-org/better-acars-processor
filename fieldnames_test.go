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
