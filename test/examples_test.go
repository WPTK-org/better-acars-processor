package test_test

import (
	"regexp"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// loadExample loads a config file the repository ships, with the variables it
// reads set, and fails on any error or warning.
func loadExample(t *testing.T, path string, env map[string]string) {
	t.Helper()
	for _, name := range regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)`).FindAllStringSubmatch(testutil.ReadFile(t, path), -1) {
		if _, ok := env[name[1]]; !ok && name[1] != "NAME" {
			t.Errorf("%s reads %s, which the test does not set", path, name[1])
		}
	}
	for name, value := range env {
		t.Setenv(name, value)
	}
	testutil.UseConfig(t, config.Config{})
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	config.Active, core.ConfigFilePath = config.Config{}, path
	warnings, err := config.LoadConfig()
	if err != nil || len(warnings) > 0 {
		t.Fatalf("%s: warnings %q, error %v", path, warnings, err)
	}
}

func TestComposeExampleConfig(t *testing.T) {
	loadExample(t, testutil.Repo("examples/config.yaml"), map[string]string{
		"REFERENCE_GEOLOCATION": "35.0,-40.0",
		"DISCORD_WEBHOOK":       "https://discord.com/api/webhooks/1/made-up",
	})
}

// The config the browser check of the web interface runs on (scripts/gui-check)
// must keep loading: nothing else in CI reads it.
func TestGUICheckConfig(t *testing.T) {
	loadExample(t, testutil.Repo("testdata/gui/config.yaml"), nil)
}
