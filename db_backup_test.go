package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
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
	path := copyFixtureDB(t)
	openDB(t, path)
	before := map[string]int{"acars_messages": 5, "vdlm2_messages": 3}
	if err := migrate(); err != nil {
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
	if err := migrate(); err != nil {
		t.Fatal(err)
	}
	if again := backups(t, path); len(again) != 1 {
		t.Errorf("backups after a second start = %v", again)
	}

	// The backup holds the old database.
	openDB(t, found[0])
	for table, want := range before {
		if got := len(allRows(t, table)); got != want {
			t.Errorf("backup %s has %d rows, want %d", table, got, want)
		}
	}
	if db.Migrator().HasColumn(ACARSMessage{}, "has_acars") {
		t.Error("the backup has a new column")
	}
}

func TestNewDatabaseIsNotBackedUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages.db")
	openDB(t, path)
	for range 2 {
		if err := migrate(); err != nil {
			t.Fatal(err)
		}
	}
	if found := backups(t, path); len(found) != 0 {
		t.Errorf("backups = %v", found)
	}
}
