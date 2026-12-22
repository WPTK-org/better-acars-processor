package app_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"gorm.io/gorm"
)

func backups(t *testing.T, database string) []string {
	t.Helper()
	found, err := filepath.Glob(database + ".*.bak")
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// A database is backed up before its schema changes, and only then (R32).
func TestDatabaseBackupBeforeSchemaChange(t *testing.T) {
	path := testutil.CopyFixtureDB(t)
	testutil.OpenDB(t, path)
	before := map[string]int{"acars_messages": 5, "vdlm2_messages": 3}
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	for table, want := range before {
		if got := len(allRows(t, table)); got != want {
			t.Errorf("%s has %d rows, want %d", table, got, want)
		}
	}
	found := backups(t, path)
	if len(found) != 1 {
		t.Fatalf("backups = %v", found)
	}
	info, err := os.Stat(found[0])
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("backup mode = %v, want 0600", info.Mode().Perm())
	}
	// A second start changes nothing.
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	if again := backups(t, path); len(again) != 1 {
		t.Errorf("backups after a second start = %v", again)
	}

	// The backup holds the old database.
	testutil.OpenDB(t, found[0])
	for table, want := range before {
		if got := len(allRows(t, table)); got != want {
			t.Errorf("backup %s has %d rows, want %d", table, got, want)
		}
	}
	if core.DB.Migrator().HasColumn(core.ACARSMessage{}, "has_acars") {
		t.Error("the backup has a new column")
	}
}

// Rewriting "Tower" rows is a change to the data, so it is backed up first.
func TestDatabaseBackupBeforeDirectionRewrite(t *testing.T) {
	path := testutil.CopyFixtureDB(t)
	testutil.OpenDB(t, path)
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := core.DB.Exec("UPDATE acars_messages SET direction = 'Tower' WHERE id = 1").Error; err != nil {
		t.Fatal(err)
	}
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	if found := backups(t, path); len(found) != 2 {
		t.Errorf("backups = %v, want one for the schema and one for the rewrite", found)
	}
}

// The copy is made under another name, so that a stop part way through leaves
// no unfinished file that looks like a backup.
func TestDatabaseBackupIsRenamedWhenDone(t *testing.T) {
	path := testutil.CopyFixtureDB(t)
	testutil.OpenDB(t, path)
	var target string
	err := core.DB.Callback().Raw().After("gorm:raw").Register("test:target", func(tx *gorm.DB) {
		if strings.HasPrefix(tx.Statement.SQL.String(), "VACUUM INTO") {
			target, _ = tx.Statement.Vars[0].(string)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	// SQLite names the database in full, which on Windows need not be spelled as
	// the test's path is (RUNNER~1), so the folders are compared as files.
	found := backups(t, path)
	if len(found) != 1 || filepath.Base(target) != filepath.Base(found[0])+".partial" {
		t.Fatalf("written to %q, backups = %v", target, found)
	}
	wrote, err := os.Stat(filepath.Dir(target))
	if err != nil {
		t.Fatal(err)
	}
	beside, err := os.Stat(filepath.Dir(path))
	if err != nil || !os.SameFile(wrote, beside) {
		t.Errorf("written to %q, not beside %q", target, path)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("the unfinished name is still there: %v", err)
	}
}

func TestNewDatabaseIsNotBackedUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages.db")
	testutil.OpenDB(t, path)
	for range 2 {
		if err := app.Migrate(); err != nil {
			t.Fatal(err)
		}
	}
	if found := backups(t, path); len(found) != 0 {
		t.Errorf("backups = %v", found)
	}
}
