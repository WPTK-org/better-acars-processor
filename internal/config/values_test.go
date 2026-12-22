package main

import (
	"strings"
	"testing"
)

func TestBadValues(t *testing.T) {
	for contents, want := range map[string]string{
		"ACARSProcessorSettings: {LogLevel: loud}":                                                 "LogLevel",
		"ACARSProcessorSettings: {Database: {Type: postgres}}":                                     `unknown database type "postgres"`,
		"ACARSProcessorSettings: {Database: {Enabled: true, Type: mariadb}}":                       "connection string",
		"ACARSProcessorSettings: {ProfilingPort: 70000}":                                           "ProfilingPort",
		"ACARSProcessorSettings: {ACARSHub: {ACARS: {Host: a, Port: -1}}}":                         "ACARS.Port",
		"Steps: [{Send: {Webhook: {URL: not-a-url-SECRET}}}]":                                      "step 1: Webhook: URL",
		"Steps: [{Send: {Discord: {URL: 'ftp://SECRET'}}}]":                                        "step 1: Discord: URL",
		"Steps: [{Send: {Mastodon: {Server: SECRET, AccessToken: a}}}]":                            "step 1: Mastodon: Server",
		"Steps: [{Annotate: {Tar1090: {URL: 'http://'}}}]":                                         "step 1: Tar1090: URL",
		"Steps: [{Send: {Mastodon: {Visibility: everyone}}}]":                                      "Visibility",
		"Steps: [{Filter: {Builtin: {RequireAllRegexMatches: ['(']}}, Send: {Webhook: {URL: x}}}]": "bad regex",
	} {
		useConfig(t, Config{})
		old, oldRegexes := configFilePath, CompiledRegexes
		t.Cleanup(func() { configFilePath, CompiledRegexes = old, oldRegexes })
		configFilePath, CompiledRegexes = writeConfig(t, contents), PrecompiledRegex{}
		_, err := LoadConfig()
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
	useConfig(t, Config{})
	old, oldRegexes := configFilePath, CompiledRegexes
	t.Cleanup(func() { configFilePath, CompiledRegexes = old, oldRegexes })
	configFilePath, CompiledRegexes = writeConfig(t, `
ACARSProcessorSettings: {LogLevel: loud}
Steps:
  - Filter: {Builtin: {RequireAllRegexMatches: ["("]}}
  - Annotate: {ADSB: {APIKey: a, ReferenceGeolocation: here}}
`), PrecompiledRegex{}
	_, err := LoadConfig()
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
	useConfig(t, Config{})
	old := configFilePath
	t.Cleanup(func() { configFilePath = old })
	configFilePath = writeConfig(t, "ACARSProcessorSettings: {MessageQueueSize: many, LogLevel: loud}\n")
	_, err := LoadConfig()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"MessageQueueSize", "LogLevel"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v: lacks %q", err, want)
		}
	}
}
