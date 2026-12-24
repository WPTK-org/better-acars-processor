package app_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func setupDatabase(t *testing.T, c core.ACARSProcessorDatabaseConfig) error {
	t.Helper()
	oldConfig, oldDB, oldPath := config.Active, core.DB, core.SqlitePath
	t.Cleanup(func() { config.Active, core.DB, core.SqlitePath = oldConfig, oldDB, oldPath })
	core.Settings.Database = c
	err := core.InitDatabase()
	if err == nil {
		sqlDB, dbErr := core.DB.DB()
		if dbErr != nil {
			t.Fatal(dbErr)
		}
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	return err
}

func TestDatabaseType(t *testing.T) {
	for name, c := range map[string]struct {
		config core.ACARSProcessorDatabaseConfig
		ok     bool
	}{
		"empty":   {core.ACARSProcessorDatabaseConfig{Enabled: true, SQLiteDatabasePath: ":memory:"}, true},
		"sqlite":  {core.ACARSProcessorDatabaseConfig{Enabled: true, Type: "sqlite", SQLiteDatabasePath: ":memory:"}, true},
		"unknown": {core.ACARSProcessorDatabaseConfig{Enabled: true, Type: "postgres", SQLiteDatabasePath: ":memory:"}, false},
		// Disabled means in memory, whatever else is set.
		"disabled mariadb": {core.ACARSProcessorDatabaseConfig{Type: "mariadb", ConnectionString: "user:pw@tcp(127.0.0.1:1)/db"}, true},
		"disabled unknown": {core.ACARSProcessorDatabaseConfig{Type: "postgres"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := setupDatabase(t, c.config); (err == nil) != c.ok {
				t.Errorf("error = %v", err)
			}
			if files, _ := os.ReadDir("."); len(files) != 0 {
				t.Errorf("created %v", files)
			}
		})
	}
}

// The configured folder is created (not the default one), and the database
// file is readable by its owner only.
func TestSQLiteCreatesFolderAndPrivateFile(t *testing.T) {
	t.Chdir(t.TempDir())
	path := filepath.Join("data", "sub", "messages.db")
	if err := setupDatabase(t, core.ACARSProcessorDatabaseConfig{Enabled: true, SQLiteDatabasePath: path}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no such permissions.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestSQLiteDefaultPath(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := setupDatabase(t, core.ACARSProcessorDatabaseConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("messages.db"); err != nil {
		t.Error(err)
	}
}

func TestMariaDBDSN(t *testing.T) {
	got, err := core.MariaDBDSN("user_name:pa?ss#wd@tcp(127.0.0.1:3306)/dbname?charset=utf8mb4")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"user_name:pa?ss#wd@tcp(127.0.0.1:3306)/dbname", "parseTime=true", "charset=utf8mb4"} {
		if !strings.Contains(got, want) {
			t.Errorf("DSN %q lacks %q", got, want)
		}
	}
	// The error must not repeat the connection string.
	_, err = core.MariaDBDSN("user:SECRET@tcp(127.0.0.1:3306")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("error = %v", err)
	}
	// The driver panics for an option it no longer has.
	_, err = core.MariaDBDSN("user:SECRET@tcp(127.0.0.1:3306)/dbname?strict=true")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("error = %v", err)
	}
	if err := setupDatabase(t, core.ACARSProcessorDatabaseConfig{Enabled: true, Type: "mysql"}); err == nil {
		t.Error("no error without a connection string")
	}
}

// With the database off, messages still go to the in-memory database, so the
// similarity filter can compare with earlier ones.
func TestDisabledDatabaseKeepsHistory(t *testing.T) {
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{similarityStep(10)}})
	testutil.NewTestDB(t)
	q := app.NewMessageQueue(10)
	app.ReadStdin(strings.NewReader(line(madeUpACARS, "MADE UP ACARS HISTORY")+line(madeUpVDLM2, "ANOTHER FROM VDL")), q)
	runWorkers(t, q.Messages, app.NewPipeline(config.Active.Steps, core.NewStore()).Process)
	waitProcessed(t, 1, 1)

	f := filters.BuiltinFilter{}
	f.PreviousMessageSimilarity.Similarity = 0.9
	for _, text := range []string{"MADE UP ACARS HISTORY", "ANOTHER FROM VDL"} {
		filtered, _, err := f.Filter(nil, core.APMessage{core.ACARSProcessorPrefix + "MessageText": text})
		if err != nil {
			t.Fatal(err)
		}
		if !filtered {
			t.Errorf("%q was not seen as a repeat", text)
		}
	}
}
