package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeConfig writes a config file and returns its path.
func writeConfig(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// An empty config gets the runtime defaults and turns nothing on.
func TestEmptyConfigDefaults(t *testing.T) {
	c := loadConfig(t, writeConfig(t, ""))
	s := c.ACARSProcessorSettings
	if s.LogLevel != "info" || s.MessageQueueSize != 1000 || s.ACARSHub.MaxConcurrentRequests != 1 {
		t.Errorf("settings = %+v", s)
	}
	if s.Database.Enabled || s.Database.Type != "sqlite" || s.Database.SQLiteDatabasePath != "./messages.db" {
		t.Errorf("database = %+v", s.Database)
	}
	if s.ProfilingPort != 0 {
		t.Errorf("ProfilingPort = %d", s.ProfilingPort)
	}
	if h := s.ACARSHub; h.ACARS.Host != "" || h.ACARS.Port != 0 || h.VDLM2.Host != "" || h.VDLM2.Port != 0 {
		t.Errorf("a source is on: %+v", h)
	}
	if len(c.Steps) != 0 {
		t.Errorf("steps = %+v", c.Steps)
	}
}

func TestDefaultsFillWhatIsInUse(t *testing.T) {
	c := loadConfig(t, writeConfig(t, `
ACARSProcessorSettings:
  MessageQueueSize: 5
  ACARSHub:
    ACARS: {Host: a}
    VDLM2: {Host: b, Port: 1}
Steps:
  - Send:
      Webhook: {URL: "http://example.invalid/"}
      Mastodon: {Server: "http://example.invalid/", AccessToken: made-up}
  - Send: {}
`))
	s := c.ACARSProcessorSettings
	if s.MessageQueueSize != 5 || s.ACARSHub.ACARS.Port != 15550 || s.ACARSHub.VDLM2.Port != 1 {
		t.Errorf("settings = %+v", s)
	}
	send := c.Steps[0].Send
	if send.Webhook.Method != "POST" || send.Mastodon.Visibility != "unlisted" {
		t.Errorf("webhook %q, mastodon %q", send.Webhook.Method, send.Mastodon.Visibility)
	}
	if empty := c.Steps[1].Send; empty.Webhook.Method != "" || empty.Mastodon.Visibility != "" {
		t.Errorf("an unused receiver was filled in: %+v", empty)
	}
}

// containing reports whether one of the messages contains part.
func containing(messages []string, part string) bool {
	return slices.ContainsFunc(messages, func(m string) bool { return strings.Contains(m, part) })
}
