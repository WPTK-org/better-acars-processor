package main

import (
	"strings"
	"testing"
)

// The summary names what runs and nothing that is secret.
func TestStartupSummary(t *testing.T) {
	useConfig(t, Config{
		ACARSProcessorSettings: ACARSProcessorSettings{
			Database: ACARSProcessorDatabaseConfig{Enabled: true, Type: "mariadb", ConnectionString: "u:SECRET@tcp(db:3306)/x"},
			ACARSHub: ACARSHubConfig{ACARS: ACARSConnectionConfig{ACARSJSONConnection: ACARSJSONConnection{Host: "router"}}},
		},
		Steps: []ProcessingStep{{Send: ReceiverStep{
			Discord: DiscordReceiver{URL: "https://example.invalid/SECRET"},
		}}},
	})
	got := startupSummary(false)
	for _, want := range []string{"1 steps", "sources: acars,", "receivers: Discord,", "database: mariadb"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "SECRET") {
		t.Errorf("a secret in %q", got)
	}
}
