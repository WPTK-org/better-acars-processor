package config_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestUnknownKeysAreNamedWithLineNumbers(t *testing.T) {
	_, warnings := testutil.LoadWarnings(t, `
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
		"line 9: Steps[0].Filter.Ollama was removed in v2.0.0 and is ignored: use LLM, whose settings differ (see docs/llm.md)",
		"line 11: Steps[0].Filter.Builtin.AboveSignaldBm is now called AboveSignaldB: the old name stops working in a later release",
		"line 16: Steps[1].Send.Webhook.Headers[0].name is ignored because Name is also set",
	}
	if !slices.Equal(warnings, want) {
		t.Errorf("warnings:\n%q\nwant:\n%q", warnings, want)
	}
}

// Name and name are different keys: the exact one wins.
func TestExactKeyWins(t *testing.T) {
	c, _ := testutil.LoadWarnings(t, `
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
	_, warnings := testutil.LoadWarnings(t, `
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

// A top-level x- key is where the documents say to keep an anchor. Elsewhere, and
// in another case, it is a key like any other.
func TestAnchorKeysAreNotWarnedOf(t *testing.T) {
	c, warnings := testutil.LoadWarnings(t, `
x-public: &public {Public: true, AllowUnredactedPublic: true}
X-other: 1
ACARSProcessorSettings: {x-hub: 1, ACARSHub: {ACARS: {Host: a, Port: 1}}}
Steps:
  - Send: {Webhook: {<<: *public, URL: "http://example.invalid/", PayloadGoTemplate: x}}
`)
	want := []string{
		"line 3: X-other is not a setting and is ignored",
		"line 4: ACARSProcessorSettings.x-hub is not a setting and is ignored",
	}
	if !slices.Equal(warnings, want) {
		t.Errorf("warnings:\n%q\nwant:\n%q", warnings, want)
	}
	if !c.Steps[0].Send.Webhook.Public {
		t.Error("the anchor was not merged")
	}
}

func TestStepsThatDoNothingAreReported(t *testing.T) {
	_, warnings := testutil.LoadWarnings(t, "Steps:\n  - {}\n")
	for _, want := range []string{"step 1 has nothing to do", "no receiver", "no ACARSHub host"} {
		if !testutil.Containing(warnings, want) {
			t.Errorf("warnings %q lack %q", warnings, want)
		}
	}
}

// One warning says all that is missing.
func TestEmptyConfigIsReportedOnce(t *testing.T) {
	const source, receiver = "\nACARSProcessorSettings: {ACARSHub: {ACARS: {Host: a, Port: 1}}}\n", "\nSteps: [{Send: {Webhook: {URL: \"http://example.invalid/\"}}}]\n"
	for contents, want := range map[string][]string{
		"{}":              {"no ACARSHub host or listener is set and no receiver is configured, so only -i receives messages, which go nowhere"},
		source:            {"no receiver is configured, so messages go nowhere"},
		receiver:          {"no ACARSHub host or listener is set, so only -i receives messages"},
		source + receiver: nil,
	} {
		if _, warnings := testutil.LoadWarnings(t, contents); !slices.Equal(warnings, want) {
			t.Errorf("%s: warnings %q, want %q", contents, warnings, want)
		}
	}
}

func TestShippedConfigsHaveNoKeyWarnings(t *testing.T) {
	t.Setenv("reference_geolocation", "0,0")
	t.Setenv("acars_discord_webhook", "https://discord.com/api/webhooks/1/made-up")
	for _, path := range []string{testutil.Repo("examples/config_example.yaml"), testutil.Repo("examples/config_all_options.yaml")} {
		testutil.UseConfig(t, config.Config{})
		old := core.ConfigFilePath
		t.Cleanup(func() { core.ConfigFilePath = old })
		core.ConfigFilePath = path
		warnings, err := config.LoadConfig()
		if err != nil {
			t.Errorf("%s: %s", path, err)
		}
		if len(warnings) != 0 {
			t.Errorf("%s: %q", path, warnings)
		}
	}
}

// The exact key wins over another spelling, wherever a merge puts either.
func TestExactKeyWinsOverMergedKeys(t *testing.T) {
	for name, settings := range map[string]string{
		"merged is wrong":  "ACARSProcessorSettings:\n  <<: *d\n  LogLevel: error\n",
		"local is wrong":   "ACARSProcessorSettings:\n  <<: *e\n  loglevel: debug\n",
		"both merged":      "ACARSProcessorSettings:\n  <<: [*d, *e]\n",
		"nested merge":     "ACARSProcessorSettings:\n  <<: *n\n  LogLevel: error\n",
		"local before one": "ACARSProcessorSettings:\n  LogLevel: error\n  <<: *d\n",
	} {
		c, warnings := testutil.LoadWarnings(t, "x: &d {loglevel: debug}\ny: &e {LogLevel: error}\nz: &n {<<: *d}\n"+settings)
		if got := c.ACARSProcessorSettings.LogLevel; got != "error" {
			t.Errorf("%s: LogLevel = %q", name, got)
		}
		if !testutil.Containing(warnings, "loglevel is ignored because LogLevel is also set") {
			t.Errorf("%s: warnings %q", name, warnings)
		}
	}
}

// Where nothing else sets it, a merged key in the wrong case is still used, and
// ignoring it in one place does not ignore it in another.
func TestMergedKeyIsIgnoredOnlyWhereItConflicts(t *testing.T) {
	c, _ := testutil.LoadWarnings(t, `
ACARSProcessorSettings:
  ACARSHub:
    ACARS:
      <<: &d {host: merged}
      Host: local
    VDLM2:
      <<: *d
`)
	hub := c.ACARSProcessorSettings.ACARSHub
	if hub.ACARS.Host != "local" || hub.VDLM2.Host != "merged" {
		t.Errorf("ACARS %q, VDLM2 %q", hub.ACARS.Host, hub.VDLM2.Host)
	}
}

// Aliases are expanded to check the keys, but not without end.
func TestKeyCheckGivesUpOnAliasLoops(t *testing.T) {
	_, _, err := config.CheckKeys([]byte("Steps: &a [*a]\n"))
	if err == nil || !strings.Contains(err.Error(), "too many values") {
		t.Errorf("error %v", err)
	}
}
