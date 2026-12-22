package main

import (
	"slices"
	"testing"
)

func loadWarnings(t *testing.T, contents string) (Config, []string) {
	t.Helper()
	useConfig(t, Config{})
	oldPath, oldRegexes := configFilePath, CompiledRegexes
	t.Cleanup(func() { configFilePath, CompiledRegexes = oldPath, oldRegexes })
	configFilePath, CompiledRegexes = writeConfig(t, contents), PrecompiledRegex{}
	warnings, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	return config, warnings
}

func TestUnknownKeysAreNamedWithLineNumbers(t *testing.T) {
	_, warnings := loadWarnings(t, `
ACARSProcessorSettings:
  Loglevel: debug
  Recievers: true
  ACARSHub:
    ACARS: {Host: a, Module: 1}
Steps:
  - Filter:
      Ollama: {}
      Builtin:
        AboveSignaldBm: -20
  - Send:
      Webhook:
        URL: http://example.invalid/
        Headers:
          - {Name: a, name: b, Value: c}
        PayloadGoTemplate: x
`)
	want := []string{
		"line 3: ACARSProcessorSettings.Loglevel should be written LogLevel: it is used for now, a later release rejects it",
		"line 4: ACARSProcessorSettings.Recievers is not a setting and is ignored",
		"line 6: ACARSProcessorSettings.ACARSHub.ACARS.Module is not a setting and is ignored",
		"line 9: Steps[0].Filter.Ollama was removed in v2.0.0 and is ignored",
		"line 11: Steps[0].Filter.Builtin.AboveSignaldBm is now called AboveSignaldB: the old name stops working in a later release",
		"line 16: Steps[1].Send.Webhook.Headers[0].name is ignored because Name is also set",
	}
	if !slices.Equal(warnings, want) {
		t.Errorf("warnings:\n%q\nwant:\n%q", warnings, want)
	}
}

// Name and name are different keys: the exact one wins.
func TestExactKeyWins(t *testing.T) {
	c, _ := loadWarnings(t, `
ACARSProcessorSettings:
  loglevel: trace
  LogLevel: warn
  ACARSHub: {ACARS: {Host: "yes", host: other}}
Steps:
  - Filter: {Builtin: {HasText: yes}}
    Send: {Webhook: {URL: "http://example.invalid/", PayloadGoTemplate: "a: yes"}}
`)
	s := c.ACARSProcessorSettings
	if s.LogLevel != "warn" || s.ACARSHub.ACARS.Host != "yes" {
		t.Errorf("LogLevel %q, Host %q", s.LogLevel, s.ACARSHub.ACARS.Host)
	}
	if b := c.Steps[0].Filter.Builtin; b.HasText == nil || !*b.HasText {
		t.Errorf("HasText = %v", b.HasText)
	}
	if got := c.Steps[0].Send.Webhook.PayloadGoTemplate; got != "a: yes" {
		t.Errorf("template = %q", got)
	}
}

// Anchors and merge keys are followed.
func TestKeysBehindAnchorsAreChecked(t *testing.T) {
	_, warnings := loadWarnings(t, `
ACARSProcessorSettings:
  ACARSHub:
    ACARS: &hub
      Host: a
      Prot: 1
    VDLM2:
      <<: *hub
Steps:
  - Filter: {Builtin: {HasText: true}}
    Send: {Webhook: {URL: "http://example.invalid/", PayloadGoTemplate: x}}
`)
	want := []string{
		"line 6: ACARSProcessorSettings.ACARSHub.ACARS.Prot is not a setting and is ignored",
		"line 6: ACARSProcessorSettings.ACARSHub.VDLM2.Prot is not a setting and is ignored",
	}
	if !slices.Equal(warnings, want) {
		t.Errorf("warnings:\n%q\nwant:\n%q", warnings, want)
	}
}

func TestStepsThatDoNothingAreReported(t *testing.T) {
	_, warnings := loadWarnings(t, "Steps:\n  - {}\n")
	for _, want := range []string{"step 1 has nothing to do", "no receiver", "no ACARSHub host"} {
		if !containing(warnings, want) {
			t.Errorf("warnings %q lack %q", warnings, want)
		}
	}
}

func TestShippedConfigsHaveNoKeyWarnings(t *testing.T) {
	t.Setenv("reference_geolocation", "0,0")
	t.Setenv("acars_discord_webhook", "https://example.invalid/webhook")
	for _, path := range []string{"config_example.yaml", "config_all_options.yaml"} {
		useConfig(t, Config{})
		old := configFilePath
		t.Cleanup(func() { configFilePath = old })
		configFilePath = path
		warnings, err := LoadConfig()
		if err != nil {
			t.Errorf("%s: %s", path, err)
		}
		if len(warnings) != 0 {
			t.Errorf("%s: %q", path, warnings)
		}
	}
}
