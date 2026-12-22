package main

import (
	stdlog "log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm/logger"
)

func pragma(t *testing.T, name string) string {
	t.Helper()
	var v string
	if err := db.Raw("PRAGMA " + name).Scan(&v).Error; err != nil {
		t.Fatal(err)
	}
	return v
}

func assertPragmas(t *testing.T) {
	t.Helper()
	// synchronous 1 is NORMAL
	for name, want := range map[string]string{"journal_mode": "wal", "busy_timeout": "10000", "synchronous": "1"} {
		if got := pragma(t, name); got != want {
			t.Errorf("PRAGMA %s = %q, want %q", name, got, want)
		}
	}
}

func TestSQLiteOneConnectionKeepsPragmas(t *testing.T) {
	openDB(t, filepath.Join(t.TempDir(), "messages.db"))
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if got := sqlDB.Stats().MaxOpenConnections; got != 1 {
		t.Errorf("MaxOpenConnections = %d, want 1", got)
	}
	assertPragmas(t)

	// Throw the connection away; the next one must have the same pragmas.
	sqlDB.SetMaxIdleConns(0)
	before := sqlDB.Stats().MaxIdleClosed
	assertPragmas(t)
	if sqlDB.Stats().MaxIdleClosed == before {
		t.Fatal("the connection was never replaced")
	}
}

func TestSQLiteInMemory(t *testing.T) {
	newTestDB(t)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if got := sqlDB.Stats().MaxOpenConnections; got != 1 {
		t.Errorf("MaxOpenConnections = %d, want 1", got)
	}
	if sqlitePath != ":memory:" {
		t.Errorf("in-memory data source = %q, want :memory:", sqlitePath)
	}
}

// The database must be the file at exactly the configured path.
func TestSQLiteOpensExactPath(t *testing.T) {
	names := map[string]string{
		"plain":                 "messages.db",
		"spaces and hash":       "my dir #1/my #messages.db",
		"percent and non-ASCII": "100%25 été/messages%41.db",
	}
	for desc, name := range names {
		for _, style := range []string{"native", "forward slashes", "relative"} {
			t.Run(desc+"/"+style, func(t *testing.T) {
				dir := t.TempDir()
				t.Chdir(dir)
				want := filepath.Join(dir, filepath.FromSlash(name))
				// On Windows the first two start with a drive letter.
				path := want
				switch style {
				case "forward slashes":
					path = filepath.ToSlash(want)
				case "relative":
					path = "./" + name
				}
				// Creating missing folders is not what is under test here.
				if err := os.MkdirAll(filepath.Dir(want), 0o755); err != nil {
					t.Fatal(err)
				}
				openDB(t, path)
				if err := db.AutoMigrate(ACARSMessage{}); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(want); err != nil {
					t.Fatalf("database is not at %q: %s", want, err)
				}
				var opened string
				if err := db.Raw("SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&opened).Error; err != nil {
					t.Fatal(err)
				}
				wantInfo, _ := os.Stat(want)
				openedInfo, err := os.Stat(opened)
				if err != nil || !os.SameFile(wantInfo, openedInfo) {
					t.Errorf("SQLite opened %q, want %q", opened, want)
				}
				assertPragmas(t)
			})
		}
	}
}

// v2.0.3 stored times as "2006-01-02 15:04:05.999999999-07:00". New rows must
// use the same text, or old and new rows sort wrongly against each other.
func TestSQLiteTimeFormat(t *testing.T) {
	openDB(t, filepath.Join(t.TempDir(), "messages.db"))
	if err := db.AutoMigrate(ACARSMessage{}); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.FixedZone("", -5*60*60))
	m := ACARSMessage{MessageText: "made up", ProcessingFinishedAt: when}
	if err := db.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := db.Raw("SELECT CAST(processing_finished_at AS TEXT) FROM acars_messages").Scan(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if want := "2026-01-02 03:04:05.123456789-05:00"; stored != want {
		t.Errorf("stored time = %q, want %q", stored, want)
	}
	var back ACARSMessage
	if err := db.First(&back).Error; err != nil {
		t.Fatal(err)
	}
	if !back.ProcessingFinishedAt.Equal(when) {
		t.Errorf("read time = %s, want %s", back.ProcessingFinishedAt, when)
	}
}

// gorm's own logger writes to standard output, in colour, with the values of the
// query, which can be message text. Our errors are logged where they are
// returned, so it is off.
func TestGormDoesNotLog(t *testing.T) {
	var out strings.Builder
	old := logger.Default
	t.Cleanup(func() { logger.Default = old })
	logger.Default = logger.New(stdlog.New(&out, "", 0), logger.Config{LogLevel: logger.Info, Colorful: true})
	newTestDB(t)
	var found []ACARSMessage
	if err := db.Where("no_such_column = ?", "MADE UP SECRET").Find(&found).Error; err == nil {
		t.Fatal("the query worked")
	}
	if out.Len() != 0 {
		t.Errorf("gorm logged %q", out.String())
	}
}
