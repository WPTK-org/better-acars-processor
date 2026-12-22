package config_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// A config written for upstream v2.0.3 must keep loading.
func TestLoadUpstreamConfig(t *testing.T) {
	t.Setenv("reference_geolocation", "0,0")
	t.Setenv("acars_discord_webhook", "https://example.invalid/webhook")
	c := testutil.LoadTestConfig(t, testutil.Repo("testdata/upstream-v2.0.3-config.yaml"))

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
	for _, path := range []string{testutil.Repo("examples/config_example.yaml"), testutil.Repo("examples/config_all_options.yaml")} {
		if c := testutil.LoadTestConfig(t, path); len(c.Steps) == 0 {
			t.Errorf("%s: no steps", path)
		}
	}
}

func TestLoadConfigCompilesRegexes(t *testing.T) {
	testutil.LoadTestConfig(t, testutil.Repo("testdata/regex-config.yaml"))
	for _, term := range []string{"AB+C", "D.F"} {
		if core.CompiledRegexes[term] == nil {
			t.Errorf("%q was not compiled", term)
		}
	}
}

// A bad ReferenceGeolocation is reported when the config is loaded.
func TestCheckReferenceGeolocation(t *testing.T) {
	var c config.Config
	c.Steps = make([]config.ProcessingStep, 3)
	c.Steps[0].Annotate.Tar1090.ReferenceGeolocation = "1, 2"
	c.Steps[1].Annotate.Tar1090.ReferenceGeolocation = "here"
	c.Steps[2].Annotate.ADSB.ReferenceGeolocation = "91,0"
	err := config.CheckOptions(c)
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
	hub := testutil.LoadTestConfig(t, testutil.Repo("examples/config_example.yaml")).ACARSProcessorSettings.ACARSHub
	for kind, selected := range map[string][]string{"ACARS": hub.ACARS.SelectedFields, "VDLM2": hub.VDLM2.SelectedFields} {
		for _, field := range []string{core.ACARSProcessorPrefix + "ICAO", core.ACARSProcessorPrefix + "TailCode"} {
			if !slices.Contains(selected, field) {
				t.Errorf("%s does not select %s", kind, field)
			}
		}
	}
}

// The deprecated HTTPServer.Address is the same HOST:PORT or off that -listen
// takes, so a file that says off is not refused.
func TestCheckSettingsAddress(t *testing.T) {
	for address, ok := range map[string]bool{"": true, "off": true, "OFF": true, "127.0.0.1:8080": true, ":8080": true, "nonsense": false, "127.0.0.1:99999": false} {
		settings := core.ACARSProcessorSettings{HTTPServer: core.HTTPServerConfig{Address: address}} //nolint:staticcheck // exercises the deprecated key, which still works
		if err := config.CheckSettings(settings); (err == nil) != ok {
			t.Errorf("%q: %v", address, err)
		}
	}
}
