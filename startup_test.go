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

// Only SQLite can be in memory: MariaDB ignores a leftover SQLite path.
func TestStartupSummaryDatabase(t *testing.T) {
	for _, c := range []struct {
		database ACARSProcessorDatabaseConfig
		want     string
	}{
		{ACARSProcessorDatabaseConfig{Enabled: true, Type: "mariadb", SQLiteDatabasePath: ":memory:"}, "database: mariadb"},
		{ACARSProcessorDatabaseConfig{Enabled: true, Type: "sqlite", SQLiteDatabasePath: ":memory:"}, "database: memory"},
		{ACARSProcessorDatabaseConfig{Type: "mariadb"}, "database: memory"},
	} {
		useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{Database: c.database}})
		if got := startupSummary(false); !strings.HasSuffix(got, c.want) {
			t.Errorf("%+v: %q, want %q", c.database, got, c.want)
		}
	}
}

func TestStartupSummaryNamesEverySource(t *testing.T) {
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{ACARSHub: ACARSHubConfig{
		VDLM2:      VDLM2ConnectionConfig{ACARSJSONConnection: ACARSJSONConnection{Transport: transportUDPListen}, Port: 5555},
		Additional: []AdditionalConnectionConfig{{Tag: "IMSL", ACARSJSONConnection: ACARSJSONConnection{Host: "router"}, Port: 15557}},
	}}})
	if got := startupSummary(false); !strings.Contains(got, "sources: vdlm2, IMSL,") {
		t.Errorf("%q", got)
	}
}
