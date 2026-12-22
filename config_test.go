package main

import (
	"path/filepath"
	"testing"
)

// loadConfig runs LoadConfig on one file, starting from an empty config.
func loadConfig(t *testing.T, path string) Config {
	t.Helper()
	useConfig(t, Config{})
	oldPath, oldRegexes := configFilePath, CompiledRegexes
	t.Cleanup(func() { configFilePath, CompiledRegexes = oldPath, oldRegexes })
	configFilePath, CompiledRegexes = path, PrecompiledRegex{}
	LoadConfig()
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
