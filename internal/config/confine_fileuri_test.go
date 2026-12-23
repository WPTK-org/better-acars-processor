package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var databasePath = []any{"ACARSProcessorSettings", "Database", "SQLiteDatabasePath"}

// SQLite reads a database path that starts with "file:" as a URI, relative to the
// working folder, so such a value may not be written through the API, and one of
// the program's own files may not be named that way at all.
func TestFileURIDatabasePath(t *testing.T) {
	dir, _ := ownLayout(t)
	t.Chdir(dir)
	elsewhere := filepath.ToSlash(t.TempDir())
	for _, value := range []string{"file:/" + elsewhere + "/x.db", "file:../../x.db", "file:" + elsewhere + "/x.db", "file:x.db?mode=ro", "file:///" + elsewhere + "/x.db"} {
		for _, confirmed := range []bool{false, true} {
			err := opError(t, databasePath, value, "beside.db", dir, confirmed)
			var outside *OutsideError
			if !errors.As(err, &outside) || outside.Own {
				t.Errorf("%s (password %v): %v", value, confirmed, err)
			}
		}
	}
	for _, value := range []string{"file:auth.json", "file:./auth.json", "file:auth.json?mode=ro", "file:///" + filepath.ToSlash(filepath.Join(dir, "auth.json")), "file:%61uth.json"} {
		for _, confirmed := range []bool{false, true} {
			wantOwn(t, opError(t, databasePath, value, "beside.db", dir, confirmed), value)
		}
		// The check at load, for a value the running file has.
		_, _, err := Parse(configWith(t, databasePath, value), dir, Options{Sandbox: true})
		if err == nil || !strings.Contains(err.Error(), OwnFileMessage) {
			t.Errorf("%s: the check says %v", value, err)
		}
		wantOwn(t, opError(t, databasePath, value, value, dir, false), "a running value: "+value)
	}
	// A URI that names a file of its own is left to load as it did.
	if _, _, err := Parse(configWith(t, databasePath, "file:other.db?mode=memory"), dir, Options{Sandbox: true}); err != nil && strings.Contains(err.Error(), OwnFileMessage) {
		t.Errorf("the check refuses a file that is not an own file: %v", err)
	}
}

// The database file the program writes when the config names none is no news to
// it: the running config has it written already.
func TestDefaultDatabaseFileIsAlreadyWritten(t *testing.T) {
	dir, _ := ownLayout(t)
	existingFile(t, dir, "messages.db")
	run := func(running string) error {
		_, err := ApplyOpsConfirmed([]byte(running), nil, nil, []Op{{Op: "set", Path: databasePath, Value: "./messages.db"}}, dir, false)
		return err
	}
	if err := run("ACARSProcessorSettings:\n  Database: {Enabled: true}\n"); err != nil {
		t.Errorf("the default file is refused: %v", err)
	}
	// With no database, the program writes no file, and so there is news.
	var exists *ExistsError
	if err := run("ACARSProcessorSettings:\n  Database: {Enabled: false}\n"); !errors.As(err, &exists) {
		t.Errorf("a file the program does not write is let through: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "messages.db")); err != nil {
		t.Fatal(err)
	}
}
