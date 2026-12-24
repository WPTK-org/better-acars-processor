package app_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"github.com/ncruces/go-sqlite3"
	"gorm.io/gorm"
)

// The database fails in the ways it does on a machine: the disk is full, it can
// only be read, another program holds it. A message goes on all the same and the
// failure is counted, and what comes once the fault has gone is saved. The mark of
// a message handled in between is written then.
func TestDatabaseFaultsWhileRunning(t *testing.T) {
	set := func(t *testing.T, pragma string) {
		t.Helper()
		if err := core.DB.Exec("PRAGMA " + pragma).Error; err != nil {
			t.Fatal(err)
		}
	}
	for name, fault := range map[string]struct {
		begin func(t *testing.T, path string) (end func())
		want  sqlite3.ErrorCode
	}{
		"full": {func(t *testing.T, _ string) func() {
			// Raised by SQLite to what the file has now.
			set(t, "max_page_count = 1")
			return func() { set(t, "max_page_count = 1073741823") }
		}, sqlite3.FULL},
		"read-only": {func(t *testing.T, _ string) func() {
			set(t, "query_only = 1")
			return func() { set(t, "query_only = 0") }
		}, sqlite3.READONLY},
		"held by another program": {func(t *testing.T, path string) func() {
			set(t, "busy_timeout = 20")
			other, err := sql.Open("sqlite3", core.SqliteDSN(path)+"&_txlock=immediate")
			if err != nil {
				t.Fatal(err)
			}
			lock, err := other.Begin()
			if err != nil {
				t.Fatal(err)
			}
			return func() { _ = lock.Rollback(); _ = other.Close() }
		}, sqlite3.BUSY},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.ResetStats(t)
			path := migratedDB(t, 0)
			app.TakeUnwritten(core.OpenedDatabase())
			// Longer than what a page has left.
			long := strings.Repeat("MADE UP ", 1500)
			q := app.NewMessageQueue(5)
			send := func(text string) {
				app.Ingest("test", "", []byte(strings.TrimSpace(line(madeUpACARS, text))), q, q.Add)
			}
			send("BEFORE")
			before := <-q.Messages

			end := fault.begin(t, path)
			if err := core.DB.Create(&core.ACARSMessage{MessageText: long}).Error; !errors.Is(err, fault.want) {
				t.Fatalf("a save says %v, want %v", err, fault.want)
			}
			for range 3 {
				send(long)
			}
			if n := len(q.Messages); n != 3 {
				t.Errorf("%d of 3 messages went on", n)
			}
			if n := app.DatabaseFailures.Load(); n != 3 {
				t.Errorf("%d failures counted, want 3", n)
			}
			for len(q.Messages) > 0 {
				app.MarkProcessed(<-q.Messages) // never saved, so nothing to mark
			}
			app.MarkProcessed(before)
			// A full disk may still have room for the mark.
			if left, err := app.WriteUnwritten(); fault.want != sqlite3.FULL && (left != 1 || err == nil) {
				t.Errorf("%d marks wait while the fault lasts: %v", left, err)
			}

			end()
			if left, err := app.WriteUnwritten(); left != 0 || err != nil {
				t.Errorf("%d marks wait after it: %v", left, err)
			}
			send("AFTER")
			var rows []core.ACARSMessage
			if err := core.DB.Order("id").Find(&rows).Error; err != nil {
				t.Fatal(err)
			}
			if len(rows) != 2 || rows[0].MessageText != "BEFORE" || !rows[0].Processed || rows[1].MessageText != "AFTER" || rows[1].Processed {
				t.Errorf("%d rows: %+v", len(rows), rows)
			}
		})
	}
}

// A database file that cannot be used stops the start with a reason, and is left
// as it is.
func TestAnUnusableDatabaseIsRefusedAndLeftAlone(t *testing.T) {
	made := func(t *testing.T, path string) []byte {
		t.Helper()
		testutil.OpenDB(t, path)
		err := app.Migrate()
		sqlDB, openErr := core.DB.DB()
		if err = errors.Join(err, openErr); err != nil {
			t.Fatal(err)
		}
		if err := sqlDB.Close(); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	for name, tc := range map[string]struct {
		data func(whole []byte) []byte
		mode os.FileMode
		want string
	}{
		"not a database": {func([]byte) []byte { return []byte(strings.Repeat("this is no database ", 400)) }, 0o600, "not a database"},
		"cut short":      {func(whole []byte) []byte { return whole[:len(whole)/2] }, 0o600, "malformed"},
		"read-only":      {func(whole []byte) []byte { return whole }, 0o400, "unable to open"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.mode == 0o400 && os.Geteuid() == 0 {
				t.Skip("root writes to anything")
			}
			useProgramGlobals(t)
			dir := t.TempDir()
			path := filepath.Join(dir, "messages.db")
			data := tc.data(made(t, path))
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, tc.mode); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(path, 0o600) }) // or Windows cannot delete it
			host := newHost(t, app.HostOptions{ConfigDir: dir})
			text := "ACARSProcessorSettings: {LogLevel: warn, Database: {Enabled: true, SQLiteDatabasePath: '" + path + "'}}\nSteps: []\n"
			err := host.Start(context.Background(), []byte(text), dir, "config.yaml")
			if err == nil {
				host.Stop()
				t.Fatal("it started")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the start says %v, want %q", err, tc.want)
			}
			if now, err := os.ReadFile(path); err != nil || !bytes.Equal(now, data) {
				t.Errorf("the file was changed: %d bytes, %d before, %v", len(now), len(data), err)
			}
		})
	}
}

// databaseIs is all there is in the open database: its schema, and the rows of
// both kinds of message.
func databaseIs(t *testing.T) (schema []string, rows map[string][]map[string]any) {
	t.Helper()
	if err := core.DB.Raw("SELECT sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY name").Scan(&schema).Error; err != nil {
		t.Fatal(err)
	}
	return schema, map[string][]map[string]any{"ACARS": allRows(t, "acars_messages"), "VDLM2": allRows(t, "vdlm2_messages")}
}

// An upgrade that is cut off, before any one of its statements, is finished by the
// next start as if it had never been cut. A start after that changes nothing.
func TestUpgradeCutOffAtAnyStatement(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	v2, err := os.ReadFile(testutil.CopyFixtureDB(t))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// start opens the database at path, runs Migrate with before called ahead of
	// each statement that writes, and looks at what there is.
	start := func(t *testing.T, path string, before func(tx *gorm.DB)) error {
		t.Helper()
		testutil.OpenDB(t, path)
		if err := core.DB.Callback().Raw().Before("gorm:raw").Register("test:before", before); err != nil {
			t.Fatal(err)
		}
		return app.Migrate()
	}
	fresh := func(name string) string {
		path := filepath.Join(dir, name+".db")
		if err := os.WriteFile(path, v2, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	var statements []string
	note := func(tx *gorm.DB) { statements = append(statements, tx.Statement.SQL.String()) }
	whole := fresh("whole")
	if err := start(t, whole, note); err != nil {
		t.Fatal(err)
	}
	schema, rows := databaseIs(t)
	upgrade := statements
	if len(upgrade) < 20 {
		t.Fatalf("the upgrade is %d statements: %q", len(upgrade), upgrade)
	}
	statements = nil
	if err := start(t, whole, note); err != nil {
		t.Fatal(err)
	}
	for _, s := range statements {
		if s := strings.ToUpper(strings.TrimSpace(s)); !strings.HasPrefix(s, "PRAGMA") && !strings.HasPrefix(s, "SELECT") {
			t.Errorf("a second start runs %s", s)
		}
	}
	if s, r := databaseIs(t); !reflect.DeepEqual(s, schema) || !reflect.DeepEqual(r, rows) {
		t.Error("a second start changed something")
	}

	for n, statement := range upgrade {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			path, count := fresh(fmt.Sprintf("cut%d", n)), 0
			// All that would follow fails too, as after a power cut.
			_ = start(t, path, func(tx *gorm.DB) {
				if count >= n {
					_ = tx.AddError(errors.New("made-up cut"))
				}
				count++
			})
			if count == 0 {
				t.Fatal("no statement was run")
			}
			if err := start(t, path, func(*gorm.DB) {}); err != nil {
				t.Fatalf("cut before %.90q, the next start fails: %v", statement, err)
			}
			s, r := databaseIs(t)
			if !reflect.DeepEqual(r, rows) {
				t.Errorf("cut before %.90q: the rows are not the same", statement)
			}
			if !reflect.DeepEqual(s, schema) {
				t.Errorf("cut before %.90q: the schema is\n%q\nwant\n%q", statement, s, schema)
			}
		})
	}
}
