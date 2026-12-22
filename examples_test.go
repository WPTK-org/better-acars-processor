package main

import (
	"regexp"
	"testing"
)

// loadExample loads a config file the repository ships, with the variables it
// reads set, and fails on any error or warning.
func loadExample(t *testing.T, path string, env map[string]string) {
	t.Helper()
	for _, name := range regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)`).FindAllStringSubmatch(readFile(t, path), -1) {
		if _, ok := env[name[1]]; !ok && name[1] != "NAME" {
			t.Errorf("%s reads %s, which the test does not set", path, name[1])
		}
	}
	for name, value := range env {
		t.Setenv(name, value)
	}
	useConfig(t, Config{})
	old := configFilePath
	t.Cleanup(func() { configFilePath = old })
	config, configFilePath = Config{}, path
	warnings, err := LoadConfig()
	if err != nil || len(warnings) > 0 {
		t.Fatalf("%s: warnings %q, error %v", path, warnings, err)
	}
}

func TestComposeExampleConfig(t *testing.T) {
	loadExample(t, "examples/config.yaml", map[string]string{
		"REFERENCE_GEOLOCATION": "35.0,-40.0",
		"DISCORD_WEBHOOK":       "https://discord.com/api/webhooks/1/made-up",
	})
}
