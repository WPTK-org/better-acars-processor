package config_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestBadValues(t *testing.T) {
	for contents, want := range map[string]string{
		"ACARSProcessorSettings: {LogLevel: loud}":                                                 "LogLevel",
		"ACARSProcessorSettings: {Database: {Type: postgres}}":                                     `unknown database type "postgres"`,
		"ACARSProcessorSettings: {Database: {Enabled: true, Type: mariadb}}":                       "Database: Type is mariadb or mysql, so ConnectionString is needed",
		"ACARSProcessorSettings: {MessageQueueSize: 1000001}":                                      "MessageQueueSize: 1000001 is not from 0 to 1000000",
		"ACARSProcessorSettings: {ACARSHub: {MaxConcurrentRequests: 1001}}":                        "ACARSHub.MaxConcurrentRequests: 1001 is not from 0 to 1000",
		"ACARSProcessorSettings: {ProfilingPort: 70000}":                                           "ProfilingPort",
		"ACARSProcessorSettings: {ACARSHub: {ACARS: {Host: a, Port: -1}}}":                         "ACARS.Port",
		"Steps: [{Send: {Webhook: {URL: not-a-url-SECRET}}}]":                                      "step 1: Webhook: URL",
		"Steps: [{Send: {Discord: {URL: 'ftp://SECRET'}}}]":                                        "step 1: Discord: URL",
		"Steps: [{Send: {Mastodon: {Server: SECRET, AccessToken: a}}}]":                            "step 1: Mastodon: Server",
		"Steps: [{Annotate: {Tar1090: {URL: 'http://'}}}]":                                         "step 1: Tar1090: URL",
		"Steps: [{Send: {Mastodon: {Visibility: everyone}}}]":                                      "Visibility",
		"Steps: [{Filter: {Builtin: {RequireAllRegexMatches: ['(']}}, Send: {Webhook: {URL: x}}}]": "bad regex",
	} {
		testutil.UseConfig(t, config.Config{})
		old, oldRegexes := core.ConfigFilePath, core.CompiledRegexes
		t.Cleanup(func() { core.ConfigFilePath, core.CompiledRegexes = old, oldRegexes })
		core.ConfigFilePath, core.CompiledRegexes = testutil.WriteConfig(t, contents), core.PrecompiledRegex{}
		_, err := config.LoadConfig()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error = %v, want %q", contents, err, want)
			continue
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: the error repeats the value: %v", contents, err)
		}
	}
}

// Every problem is reported at once.
func TestAllProblemsAreReported(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	old, oldRegexes := core.ConfigFilePath, core.CompiledRegexes
	t.Cleanup(func() { core.ConfigFilePath, core.CompiledRegexes = old, oldRegexes })
	core.ConfigFilePath, core.CompiledRegexes = testutil.WriteConfig(t, `
ACARSProcessorSettings: {LogLevel: loud}
Steps:
  - Filter: {Builtin: {RequireAllRegexMatches: ["("]}}
  - Annotate: {ADSB: {APIKey: a, ReferenceGeolocation: here}}
`), core.PrecompiledRegex{}
	_, err := config.LoadConfig()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"LogLevel", "step 1: RequireAllRegexMatches", "step 2: ADSB"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v: lacks %q", err, want)
		}
	}
}

// A value of the wrong type does not hide the other problems.
func TestWrongTypeIsReportedWithTheRest(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = testutil.WriteConfig(t, "ACARSProcessorSettings: {MessageQueueSize: many, LogLevel: loud}\n")
	_, err := config.LoadConfig()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"MessageQueueSize", "LogLevel"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v: lacks %q", err, want)
		}
	}
}

// The largest sizes that are taken.
func TestLargestSizes(t *testing.T) {
	c, _, err := load(t, "ACARSProcessorSettings: {MessageQueueSize: 1000000, ACARSHub: {MaxConcurrentRequests: 1000}}\n")
	if s := c.ACARSProcessorSettings; err != nil || s.MessageQueueSize != 1_000_000 || s.ACARSHub.MaxConcurrentRequests != 1000 {
		t.Errorf("sizes %d and %d, error %v", s.MessageQueueSize, s.ACARSHub.MaxConcurrentRequests, err)
	}
}
