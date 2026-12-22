package config_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// An empty config gets the runtime defaults and turns nothing on.
func TestEmptyConfigDefaults(t *testing.T) {
	c := testutil.LoadTestConfig(t, testutil.WriteConfig(t, ""))
	s := c.ACARSProcessorSettings
	if s.LogLevel != "info" || s.MessageQueueSize != 1000 || s.ACARSHub.MaxConcurrentRequests != 1 {
		t.Errorf("settings = %+v", s)
	}
	if s.Database.Enabled || s.Database.Type != "sqlite" || s.Database.SQLiteDatabasePath != "./messages.db" {
		t.Errorf("database = %+v", s.Database)
	}
	if s.ProfilingPort != 0 { //nolint:staticcheck // exercises the deprecated key, which still works
		t.Errorf("ProfilingPort = %d", s.ProfilingPort) //nolint:staticcheck // exercises the deprecated key, which still works
	}
	if h := s.ACARSHub; h.ACARS.Host != "" || h.ACARS.Port != 0 || h.VDLM2.Host != "" || h.VDLM2.Port != 0 {
		t.Errorf("a source is on: %+v", h)
	}
	if len(c.Steps) != 0 {
		t.Errorf("steps = %+v", c.Steps)
	}
}

func TestDefaultsFillWhatIsInUse(t *testing.T) {
	c := testutil.LoadTestConfig(t, testutil.WriteConfig(t, `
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
