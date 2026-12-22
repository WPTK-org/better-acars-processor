package app_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// The summary names what runs and nothing that is secret.
func TestStartupSummary(t *testing.T) {
	testutil.UseConfig(t, config.Config{
		ACARSProcessorSettings: core.ACARSProcessorSettings{
			Database: core.ACARSProcessorDatabaseConfig{Enabled: true, Type: "mariadb", ConnectionString: "u:SECRET@tcp(db:3306)/x"},
			ACARSHub: core.ACARSHubConfig{ACARS: core.ACARSConnectionConfig{ACARSJSONConnection: core.ACARSJSONConnection{Host: "router"}}},
		},
		Steps: []config.ProcessingStep{{Send: receivers.ReceiverStep{
			Discord: receivers.DiscordReceiver{URL: "https://example.invalid/SECRET"},
		}}},
	})
	got := app.StartupSummary(false)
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
		database core.ACARSProcessorDatabaseConfig
		want     string
	}{
		{core.ACARSProcessorDatabaseConfig{Enabled: true, Type: "mariadb", SQLiteDatabasePath: ":memory:"}, "database: mariadb"},
		{core.ACARSProcessorDatabaseConfig{Enabled: true, Type: "sqlite", SQLiteDatabasePath: ":memory:"}, "database: memory"},
		{core.ACARSProcessorDatabaseConfig{Type: "mariadb"}, "database: memory"},
	} {
		testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{Database: c.database}})
		if got := app.StartupSummary(false); !strings.HasSuffix(got, c.want) {
			t.Errorf("%+v: %q, want %q", c.database, got, c.want)
		}
	}
}

func TestStartupSummaryNamesEverySource(t *testing.T) {
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{ACARSHub: core.ACARSHubConfig{
		VDLM2:      core.VDLM2ConnectionConfig{ACARSJSONConnection: core.ACARSJSONConnection{Transport: core.TransportUDPListen}, Port: 5555},
		Additional: []core.AdditionalConnectionConfig{{Tag: "IMSL", ACARSJSONConnection: core.ACARSJSONConnection{Host: "router"}, Port: 15557}},
	}}})
	if got := app.StartupSummary(false); !strings.Contains(got, "sources: vdlm2, IMSL,") {
		t.Errorf("%q", got)
	}
}
