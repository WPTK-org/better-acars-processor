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

var databaseEnabled = []any{"ACARSProcessorSettings", "Database", "Enabled"}

// The database file the program writes when the config names none is no news to
// it: the running config has it written already.
func TestDefaultDatabaseFileIsAlreadyWritten(t *testing.T) {
	dir, _ := ownLayout(t)
	existingFile(t, dir, "messages.db")
	run := func(running string, ops ...Op) error {
		_, err := ApplyOpsConfirmed([]byte(running), nil, nil, ops, dir, false)
		return err
	}
	set := setOps(databasePath, "./messages.db")
	if err := run("ACARSProcessorSettings:\n  Database: {Enabled: true}\n", set...); err != nil {
		t.Errorf("the default file is refused: %v", err)
	}
	// With no database, the program writes no file, and so nothing is in the way.
	if err := run("ACARSProcessorSettings:\n  Database: {Enabled: false}\n", set...); err != nil {
		t.Errorf("a file the program does not write is refused: %v", err)
	}
	// Turning the database on makes it news, whichever setting is changed last.
	var exists *ExistsError
	for _, ops := range [][]Op{setOps(databasePath, "./messages.db", databaseEnabled, true), setOps(databaseEnabled, true)} {
		if err := run("ACARSProcessorSettings:\n  Database: {Enabled: false}\n", ops...); !errors.As(err, &exists) {
			t.Errorf("a file the program starts to write is let through: %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "messages.db")); err != nil {
		t.Fatal(err)
	}
}

// A "file:" value the running config holds is left alone where it holds it: the
// same text in the same setting. It is not one the API can write anywhere else,
// and not in a changed form.
func TestHeldFileURIStaysWhereItIs(t *testing.T) {
	dir, _ := ownLayout(t)
	t.Chdir(dir)
	running := []byte("ACARSProcessorSettings:\n  Database: {Enabled: true, SQLiteDatabasePath: 'file:held.db'}\nSteps:\n  - Send: {JSONLines: {Path: 'file:held.jsonl'}}\n")
	apply := func(confirmed bool, ops ...Op) error {
		_, err := ApplyOpsConfirmed(running, nil, nil, ops, dir, confirmed)
		return err
	}
	outside := func(label string, err error) {
		t.Helper()
		var out *OutsideError
		if !errors.As(err, &out) || out.Own {
			t.Errorf("%s: %v", label, err)
		}
	}
	steps := func(text string) Op { return ops2(text)[0] }
	for _, confirmed := range []bool{false, true} {
		// Where it is held, as it is held, it stands.
		if err := apply(confirmed, setOps(databasePath, "file:held.db")...); err != nil {
			t.Errorf("password %v: the held value is refused: %v", confirmed, err)
		}
		// Not in another setting, whether the value is held in it or not.
		outside("the database value in a JSON Lines path", apply(confirmed, steps(`{"op":"insertStep","index":1,"step":{"Send":{"JSONLines":{"Path":"file:held.db"}}}}`)))
		outside("the JSON Lines value in the database path", apply(confirmed, setOps(databasePath, "file:held.jsonl")...))
		outside("the database value in a watchlist path", apply(confirmed, steps(`{"op":"insertStep","index":1,"step":{"Annotate":{"Watchlist":{"Path":"file:held.db"}}}}`)))
		// Not in a form that is another file or another way to open it.
		for _, form := range []string{"file:held.db?mode=ro", "file:held.db?mode=rwc", "file:Held.db", "file:./held.db", "file:held.db#", "file:%68eld.db", "file:held.db%00", "file: held.db", "file:held.db "} {
			outside(form, apply(confirmed, setOps(databasePath, form)...))
		}
	}
	// In another step the same text names the same file, as the owner's own step
	// does; a "file:" value is a reference, which asks for the password.
	second := steps(`{"op":"insertStep","index":1,"step":{"Send":{"JSONLines":{"Path":"file:held.jsonl"}}}}`)
	if err := apply(false, second); !errors.As(err, new(*ReferenceError)) {
		t.Errorf("the same file in a second step, without the password: %v", err)
	}
	if err := apply(true, second); err != nil {
		t.Errorf("the same file in a second step: %v", err)
	}
}
