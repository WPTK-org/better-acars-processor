package app_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"gorm.io/gorm"
)

// migratedDB opens and migrates a database file for a config that keeps rows
// for days.
func migratedDB(t *testing.T, days int) string {
	t.Helper()
	testutil.UseConfig(t, config.Config{})
	path := filepath.Join(t.TempDir(), "messages.db")
	testutil.OpenDB(t, path)
	core.Settings.Database.RetentionDays = days
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	return path
}

// addRows stores n ACARS rows of the given age in days.
func addRows(t *testing.T, n, age int, processed bool, text string) {
	t.Helper()
	rows := make([]core.ACARSMessage, n)
	for i := range rows {
		rows[i] = core.ACARSMessage{MessageText: text, Processed: processed}
		rows[i].CreatedAt = time.Now().AddDate(0, 0, -age)
	}
	if err := core.DB.CreateInBatches(rows, 200).Error; err != nil {
		t.Fatal(err)
	}
}

func texts(t *testing.T) (got []string) {
	t.Helper()
	if err := core.DB.Unscoped().Model(&core.ACARSMessage{}).Order("id").Pluck("message_text", &got).Error; err != nil {
		t.Fatal(err)
	}
	return got
}

func similarityStep(lookBehind int) config.ProcessingStep {
	b := filters.BuiltinFilter{}
	b.PreviousMessageSimilarity.Similarity = 0.9
	b.PreviousMessageSimilarity.MaximumLookBehind = lookBehind
	return config.ProcessingStep{Filter: filters.FilterStep{Builtin: b}}
}

func TestPruneDeletesOldProcessedRows(t *testing.T) {
	migratedDB(t, 2)
	addRows(t, 1, 3, true, "old")
	addRows(t, 1, 3, false, "old unprocessed")
	addRows(t, 1, 1, true, "new")
	if err := app.PruneDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := texts(t), []string{"old unprocessed", "new"}; !slices.Equal(got, want) {
		t.Errorf("kept %q, want %q", got, want)
	}
}

// The similarity filter still has the rows it looks back at, however old.
func TestPruneKeepsSimilarityHistory(t *testing.T) {
	migratedDB(t, 1)
	config.Active.Steps = []config.ProcessingStep{similarityStep(2), similarityStep(3)}
	for i := range 5 {
		addRows(t, 1, 10, true, strconv.Itoa(i))
	}
	if err := app.PruneDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := texts(t), []string{"2", "3", "4"}; !slices.Equal(got, want) {
		t.Errorf("kept %q, want %q", got, want)
	}
}

func TestPruneDeletesInBatches(t *testing.T) {
	migratedDB(t, 1)
	addRows(t, 1201, 3, true, strings.Repeat("made up ", 50))
	var batches []int64
	err := core.DB.Callback().Delete().After("gorm:delete").Register("test:count", func(tx *gorm.DB) {
		batches = append(batches, tx.RowsAffected)
	})
	if err != nil {
		t.Fatal(err)
	}
	before, err := strconv.Atoi(pragma(t, "page_count"))
	if err != nil {
		t.Fatal(err)
	}
	if err := app.PruneDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := []int64{500, 500, 201}; !slices.Equal(batches, want) {
		t.Errorf("batches %v, want %v", batches, want)
	}
	after, err := strconv.Atoi(pragma(t, "page_count"))
	if err != nil {
		t.Fatal(err)
	}
	if after > before/2 || pragma(t, "freelist_count") != "0" {
		t.Errorf("%d pages before, %d after: the space was not given back", before, after)
	}
}

// The space is given back a few pages at a time, so that saves get the database
// in between and a stop ends it. The next run carries on.
func TestPruneGivesSpaceBackInSteps(t *testing.T) {
	migratedDB(t, 1)
	addRows(t, 200, 3, true, strings.Repeat("made up ", 500))
	old := app.VacuumPages
	t.Cleanup(func() { app.VacuumPages = old })
	app.VacuumPages = 10
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	err := core.DB.Callback().Raw().After("gorm:raw").Register("test:stop", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "incremental_vacuum") {
			stop()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.PruneDatabase(ctx); err != nil {
		t.Fatal(err)
	}
	left, err := strconv.Atoi(pragma(t, "freelist_count"))
	if err != nil {
		t.Fatal(err)
	}
	if left <= app.VacuumPages {
		t.Fatalf("%d free pages left, want the stop to end it after one step", left)
	}
	if err := app.PruneDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := pragma(t, "freelist_count"); got != "0" {
		t.Errorf("%s free pages left after the next run", got)
	}
}

func TestRetention(t *testing.T) {
	for name, c := range map[string]struct {
		database core.ACARSProcessorDatabaseConfig
		days     int
	}{
		"off":                 {core.ACARSProcessorDatabaseConfig{}, 1},
		"off, set":            {core.ACARSProcessorDatabaseConfig{RetentionDays: 7}, 7},
		"in memory":           {core.ACARSProcessorDatabaseConfig{Enabled: true, SQLiteDatabasePath: ":memory:"}, 1},
		"on disk":             {core.ACARSProcessorDatabaseConfig{Enabled: true}, 0},
		"on disk, set":        {core.ACARSProcessorDatabaseConfig{Enabled: true, RetentionDays: 30}, 30},
		"mariadb":             {core.ACARSProcessorDatabaseConfig{Enabled: true, Type: "mariadb"}, 0},
		"mariadb, set":        {core.ACARSProcessorDatabaseConfig{Enabled: true, Type: "mariadb", RetentionDays: 2}, 2},
		"off, mariadb, unset": {core.ACARSProcessorDatabaseConfig{Type: "mariadb"}, 1},
	} {
		testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{Database: c.database}})
		if got := app.RetentionDays(); got != c.days {
			t.Errorf("%s: %d days, want %d", name, got, c.days)
		}
	}
}

func TestNegativeRetentionIsAConfigError(t *testing.T) {
	err := config.CheckSettings(core.ACARSProcessorSettings{Database: core.ACARSProcessorDatabaseConfig{RetentionDays: -1}})
	if err == nil || !strings.Contains(err.Error(), "Database.RetentionDays") {
		t.Errorf("error = %v", err)
	}
}

func TestHotQueriesUseIndexes(t *testing.T) {
	migratedDB(t, 1)
	for query, index := range map[string]string{
		"SELECT message_text FROM acars_messages WHERE processed = 1 AND deleted_at IS NULL ORDER BY id DESC LIMIT 5": "idx_acars_messages_recent",
		"SELECT id FROM vdlm2_messages WHERE processed = 1 AND created_at < '2026' ORDER BY created_at LIMIT 500":     "idx_vdlm2_messages_age",
	} {
		var plan []struct{ Detail string }
		if err := core.DB.Raw("EXPLAIN QUERY PLAN " + query).Scan(&plan).Error; err != nil {
			t.Fatal(err)
		}
		if len(plan) != 1 || !strings.Contains(plan[0].Detail, index) {
			t.Errorf("%s: plan %v, want only %s", query, plan, index)
		}
	}
}

// noIncrementalVacuum turns auto_vacuum off, as in a database from before it.
func noIncrementalVacuum(t *testing.T) {
	t.Helper()
	for _, statement := range []string{"PRAGMA auto_vacuum = 0", "VACUUM"} {
		if err := core.DB.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
}

// The switch to incremental auto_vacuum changes nothing else, and VACUUM is
// atomic, so on its own it takes no backup.
func TestUpgradeTurnsOnIncrementalVacuum(t *testing.T) {
	path := migratedDB(t, 0)
	addRows(t, 3, 1, true, "made up")
	if got := pragma(t, "auto_vacuum"); got != "2" {
		t.Fatalf("new database: auto_vacuum %s", got)
	}
	noIncrementalVacuum(t)
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	if got := pragma(t, "auto_vacuum"); got != "2" {
		t.Errorf("auto_vacuum %s, want 2", got)
	}
	if found := backups(t, path); len(found) != 0 {
		t.Errorf("backups = %v", found)
	}
}

// A VACUUM that cannot run does not stop the program. The next start tries
// again.
func TestFailedVacuumIsTriedAgain(t *testing.T) {
	path := migratedDB(t, 0)
	noIncrementalVacuum(t)
	if err := core.DB.Exec("PRAGMA busy_timeout = 1").Error; err != nil {
		t.Fatal(err)
	}
	// Another program writing to the database.
	other, err := sql.Open("sqlite3", core.SqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	tx, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("DELETE FROM acars_messages"); err != nil {
		t.Fatal(err)
	}
	logs := testutil.CaptureLogs(t)
	if err := app.Migrate(); err != nil {
		t.Fatalf("the program would not start: %v", err)
	}
	if !strings.Contains(logs.String(), "auto_vacuum") {
		t.Errorf("no warning, log: %s", logs)
	}
	if found := backups(t, path); len(found) != 0 {
		t.Errorf("backups = %v", found)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	if got := pragma(t, "auto_vacuum"); got != "2" {
		t.Errorf("auto_vacuum %s after another start, want 2", got)
	}
}

// A run stopped part way through the upgrade finishes it the next time.
func TestInterruptedUpgradeRunsAgain(t *testing.T) {
	testutil.OpenDB(t, testutil.CopyFixtureDB(t))
	for _, statement := range []string{
		"ALTER TABLE vdlm2_messages RENAME COLUMN address TO dst_address",
		"ALTER TABLE vdlm2_messages ADD COLUMN src_address text",
	} {
		if err := core.DB.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	var m core.VDLM2Message
	if err := core.DB.First(&m, 3).Error; err != nil {
		t.Fatal(err)
	}
	if d, s := m.VDL2.AVLC.Destination, m.VDL2.AVLC.Source; d.Address != "DEF002" || d.Type != "Ground station" || s.Status != "Airborne" {
		t.Errorf("destination %+v, source %+v", d, s)
	}
	if got := pragma(t, "auto_vacuum"); got != "2" {
		t.Errorf("auto_vacuum %s", got)
	}
	if len(allRows(t, "vdlm2_messages")) != 3 || len(allRows(t, "acars_messages")) != 5 {
		t.Error("rows were lost")
	}
}
