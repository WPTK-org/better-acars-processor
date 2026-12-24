package app_test

import (
	"errors"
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
	// As 3.0.0-rc.3 saves one.
	if err := core.DB.Create(&core.ACARSMessage{MessageText: "made up", From: "Tower"}).Error; err != nil {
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

// A start that fails after its backup, or is killed, left a copy of the whole
// database each time.
func TestAnUpgradeThatFailsMakesOneBackup(t *testing.T) {
	path := testutil.CopyFixtureDB(t)
	testutil.OpenDB(t, path)
	fail := true
	if err := core.DB.Callback().Raw().Before("gorm:raw").Register("test:fail", func(tx *gorm.DB) {
		if fail && strings.HasPrefix(tx.Statement.SQL.String(), "CREATE INDEX idx_vdlm2_messages_age") {
			_ = tx.AddError(errors.New("made-up full disk"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	// Left by a start that was killed, by another database, and by somebody.
	partial := path + ".20260101-000000.000.bak.partial"
	others := []string{filepath.Join(filepath.Dir(path), "other.db.20260101-000000.000.bak.partial"), path + ".mine.bak.partial"}
	for _, name := range append(others, partial) {
		if err := os.WriteFile(name, []byte("made up"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		if err := app.Migrate(); err == nil {
			t.Fatal("the upgrade worked")
		}
	}
	first := backups(t, path)
	if len(first) != 1 {
		t.Fatalf("backups = %v, want one", first)
	}
	if beside, _ := filepath.Glob(first[0] + "-*"); len(beside) > 0 {
		t.Errorf("reading the backup left %v", beside)
	}
	if core.Exists(partial) {
		t.Error("the unfinished copy is still there")
	}
	for _, name := range others {
		if !core.Exists(name) {
			t.Errorf("%s was deleted", name)
		}
	}

	// A message saved since, by the version before, is in no backup.
	if err := core.DB.Exec("INSERT INTO acars_messages (created_at, updated_at, message_text) VALUES ('2026-01-02 00:00:00+00:00', '2026-01-02 00:00:00+00:00', 'MADE UP')").Error; err != nil {
		t.Fatal(err)
	}
	fail = false
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	if found := backups(t, path); len(found) != 2 {
		t.Errorf("backups = %v, want another with the new message", found)
	}
	// The first is as the database was before anything changed it.
	testutil.OpenDB(t, first[0])
	if core.DB.Migrator().HasColumn(core.ACARSMessage{}, "has_acars") {
		t.Error("the backup has a new column")
	}
	if got := len(allRows(t, "acars_messages")); got != 5 {
		t.Errorf("the backup has %d rows, want 5", got)
	}
}
