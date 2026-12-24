package app_test

import (
	"path/filepath"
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

// CheckBytes says what -check prints, line for line.
func TestCheckBytesMatchesCheckConfig(t *testing.T) {
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	for name, text := range map[string]string{
		"good":    "Steps:\n  - Filter: {Builtin: Nothing}\n",
		"regex":   "Steps:\n  - Filter:\n      Builtin:\n        RequireRegexMatches: {Count: 1, Terms: [\"(\"]}\n",
		"unknown": "Steps: []\nMadeUpOption: 1\n",
		"empty":   "",
		"NUL":     "Steps: []\n\x00\x00",
		"UTF-16":  "\xfe\xff\x00S\x00t\x00e\x00p\x00s\x00:\x00 \x00[\x00]",
	} {
		t.Run(name, func(t *testing.T) {
			core.ConfigFilePath = testutil.WriteConfig(t, text)
			var out strings.Builder
			exit := app.CheckConfig(&out)
			lines, checkExit := app.CheckBytes([]byte(text), filepath.Dir(core.ConfigFilePath), core.ConfigFilePath)
			if got := strings.Join(lines, "\n") + "\n"; got != out.String() || checkExit != exit {
				t.Errorf("CheckBytes = %q (%d), CheckConfig = %q (%d)", got, checkExit, out.String(), exit)
			}
			if strings.Contains(text, "\x00") && !strings.Contains(out.String(), "it holds a NUL character") {
				t.Errorf("exit %d, output %q", exit, out.String())
			}
			if exit == 0 && !strings.HasSuffix(out.String(), core.ConfigFilePath+" can be used\n") {
				t.Errorf("output = %q", out.String())
			}
			if exit != 0 && (exit != config.ExitConfig || !strings.Contains(out.String(), "error: ")) {
				t.Errorf("exit %d, output %q", exit, out.String())
			}
		})
	}
}

func TestResetRunCounters(t *testing.T) {
	testutil.ResetStats(t)
	app.Finished.Store(3)
	app.BadLines.Store(2)
	core.LLMRequests.Store(1)
	app.ResetRunCounters()
	if app.Finished.Load() != 0 || app.BadLines.Load() != 0 || core.LLMRequests.Load() != 0 {
		t.Error("counters kept their values")
	}
}
