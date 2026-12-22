package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// loadConfig runs LoadConfig on one file, starting from an empty config.
func loadConfig(t *testing.T, path string) Config {
	t.Helper()
	useConfig(t, Config{})
	oldPath, oldRegexes := configFilePath, CompiledRegexes
	t.Cleanup(func() { configFilePath, CompiledRegexes = oldPath, oldRegexes })
	configFilePath, CompiledRegexes = path, PrecompiledRegex{}
	if _, err := LoadConfig(); err != nil {
		t.Fatal(err)
	}
	return config
}

// A config written for upstream v2.0.3 must keep loading.
func TestLoadUpstreamConfig(t *testing.T) {
	t.Setenv("reference_geolocation", "0,0")
	t.Setenv("acars_discord_webhook", "https://example.invalid/webhook")
	c := loadConfig(t, filepath.Join("testdata", "upstream-v2.0.3-config.yaml"))

	s := c.ACARSProcessorSettings
	if !s.Database.Enabled || s.Database.Type != "sqlite" || s.Database.SQLiteDatabasePath != "./messages.db" {
		t.Errorf("database = %+v", s.Database)
	}
	if s.ACARSHub.ACARS.Port != 15550 || s.ACARSHub.VDLM2.Port != 15555 || s.ACARSHub.VDLM2.Host != "acarshub" {
		t.Errorf("acarshub = %+v", s.ACARSHub)
	}
	if len(c.Steps) != 6 {
		t.Fatalf("%d steps, want 6", len(c.Steps))
	}
	if got := c.Steps[1].Filter.Builtin.DictionaryPhraseLengthMinimum; got != 2 {
		t.Errorf("DictionaryPhraseLengthMinimum = %d", got)
	}
	if got := c.Steps[3].Annotate.Tar1090.ReferenceGeolocation; got != "0,0" {
		t.Errorf("ReferenceGeolocation = %q, want the environment variable", got)
	}
	if got := c.Steps[5].Send.Discord.URL; got != "https://example.invalid/webhook" {
		t.Errorf("Discord URL = %q, want the environment variable", got)
	}
}

func TestLoadShippedConfigs(t *testing.T) {
	for _, path := range []string{"config_example.yaml", "config_all_options.yaml"} {
		if c := loadConfig(t, path); len(c.Steps) == 0 {
			t.Errorf("%s: no steps", path)
		}
	}
}

func TestLoadConfigCompilesRegexes(t *testing.T) {
	loadConfig(t, filepath.Join("testdata", "regex-config.yaml"))
	for _, term := range []string{"AB+C", "D.F"} {
		if CompiledRegexes[term] == nil {
			t.Errorf("%q was not compiled", term)
		}
	}
}

// A bad ReferenceGeolocation is reported when the config is loaded.
func TestCheckReferenceGeolocation(t *testing.T) {
	var c Config
	c.Steps = make([]ProcessingStep, 3)
	c.Steps[0].Annotate.Tar1090.ReferenceGeolocation = "1, 2"
	c.Steps[1].Annotate.Tar1090.ReferenceGeolocation = "here"
	c.Steps[2].Annotate.ADSB.ReferenceGeolocation = "91,0"
	err := checkOptions(c)
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"step 2: Tar1090", "step 3: ADSB"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v: does not name %s", err, want)
		}
	}
	if strings.Contains(err.Error(), "step 1") {
		t.Errorf("%v: step 1 is fine", err)
	}
}

// The annotators look an aircraft up by ICAO address or tail code, so the
// example's field lists keep both.
func TestExampleConfigSelectsAircraftIdentifiers(t *testing.T) {
	t.Setenv("reference_geolocation", "0,0")
	hub := loadConfig(t, "config_example.yaml").ACARSProcessorSettings.ACARSHub
	for kind, selected := range map[string][]string{"ACARS": hub.ACARS.SelectedFields, "VDLM2": hub.VDLM2.SelectedFields} {
		for _, field := range []string{ACARSProcessorPrefix + "ICAO", ACARSProcessorPrefix + "TailCode"} {
			if !slices.Contains(selected, field) {
				t.Errorf("%s does not select %s", kind, field)
			}
		}
	}
}
