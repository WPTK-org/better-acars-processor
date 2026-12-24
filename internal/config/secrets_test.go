package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestSecretsFromFiles(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	dir := t.TempDir()
	for name, contents := range map[string]string{
		"hook": "http://example.invalid/hook\n",
		"key":  "  made-up-key\r\n",
		// As PowerShell 5.1 writes a file, with a byte order mark in front.
		"marked": "\ufeffmade-up-mark\r\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(dir, "config.yaml")
	// One path is absolute, the other relative to the config file.
	err := os.WriteFile(core.ConfigFilePath, []byte(`
ACARSProcessorSettings:
  Database: {SQLiteDatabasePath: "file:some.db?mode=memory"}
Steps:
  - Send:
      Discord: {URL: "file:`+filepath.ToSlash(filepath.Join(dir, "hook"))+`"}
      NewRelic: {APIKey: "file:key"}
      Webhook: {URL: "http://example.invalid/", Headers: [{Name: a, Value: "file:key"}, {Name: b, Value: "file:marked"}], PayloadGoTemplate: "file:key"}
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.LoadConfig(); err != nil {
		t.Fatal(err)
	}
	send := config.Active.Steps[0].Send
	if send.Discord.URL != "http://example.invalid/hook" || send.NewRelic.APIKey != "made-up-key" || send.Webhook.Headers[0].Value != "made-up-key" {
		t.Errorf("got %q, %q, %q", send.Discord.URL, send.NewRelic.APIKey, send.Webhook.Headers[0].Value)
	}
	if got := send.Webhook.Headers[1].Value; got != "made-up-mark" {
		t.Errorf("a file with a byte order mark is read as %q", got)
	}
	// Only secrets are read from files.
	if got := send.Webhook.PayloadGoTemplate; got != "file:key" {
		t.Errorf("template = %q", got)
	}
	if got := core.Settings.Database.SQLiteDatabasePath; got != "file:some.db?mode=memory" {
		t.Errorf("database path = %q", got)
	}
}

func TestUnreadableSecretNamesTheField(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = testutil.WriteConfig(t, "Steps:\n  - Send: {Discord: {URL: \"file:SECRET-not-there\"}}\n")
	_, err := config.LoadConfig()
	if err == nil || !strings.Contains(err.Error(), "step 1: Discord: URL") {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), "SECRET") {
		t.Errorf("the error repeats the value: %v", err)
	}
}

// A path to another machine would hand it this account's Windows sign-in.
func TestSecretFilesOnANetworkShareAreRefused(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	for _, path := range []string{`\\CANARY.invalid\share\file`, "//CANARY.invalid/share/file", `\\.\pipe\CANARY`} {
		core.ConfigFilePath = testutil.WriteConfig(t, "Steps:\n  - Send: {Discord: {URL: 'file:"+path+"'}}\n")
		_, err := config.LoadConfig()
		if err == nil || !strings.Contains(err.Error(), "network share or device path") || strings.Contains(err.Error(), "CANARY") {
			t.Errorf("%s: %v", path, err)
		}
	}
}
