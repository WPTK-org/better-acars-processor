package config

import (
	"bytes"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// databaseFilesIn lists the files under the folders that are SQLite databases,
// by their header, so that the -wal and -shm files beside one are not counted.
func databaseFilesIn(t *testing.T, folders ...string) (found []string) {
	t.Helper()
	for _, folder := range folders {
		_ = filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if head, err := os.ReadFile(p); err == nil && bytes.HasPrefix(head, []byte("SQLite format 3\x00")) {
					found = append(found, p)
				}
			}
			return nil
		})
	}
	return found
}

// openAsTheProgramDoes opens a database the way core.InitSQLite does, with the
// same resolution of a relative name and the same URI, and makes the file by
// writing a table to it.
func openAsTheProgramDoes(value string) error {
	db, err := sql.Open("sqlite3", core.SqliteDSN(core.BesideConfig(value)))
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	_, err = db.Exec("CREATE TABLE made_up (x)")
	return err
}

// The file a "file:" database path opens is the file uriFile says it is, in every
// way SQLite reads such a path: the load check judges the one and the program
// opens the other. A form that opens no file at all may be judged as one (the
// check is then stricter than it need be) but a file that is opened must be
// the one named.
func TestURIFileIsTheFileTheProgramOpens(t *testing.T) {
	work, other := t.TempDir(), t.TempDir()
	for _, p := range []*string{&work, &other} {
		real, err := filepath.EvalSymlinks(*p)
		if err != nil {
			t.Fatal(err)
		}
		*p = real
	}
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(work, "settings.yaml")
	for _, folder := range []string{"sub", RecordingFolder} {
		if err := os.MkdirAll(filepath.Join(work, folder), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(work)
	slash := filepath.ToSlash(other)
	rooted := strings.TrimPrefix(slash, "/")
	values := map[string]string{
		"plain":                    "plain.db",
		"plain dotted":             "./sub/../plain.db",
		"plain absolute":           filepath.Join(other, "plain-abs.db"),
		"plain with a percent":     "q%61.db",
		"plain with a question":    "q?x.db",
		"plain with a hash":        "q#x.db",
		"relative":                 "file:rel.db",
		"relative dotted":          "file:./sub/../rel2.db",
		"relative in a folder":     "file:sub/rel3.db",
		"absolute":                 "file:" + slash + "/abs.db",
		"absolute, one slash":      "file:/" + rooted + "/abs2.db",
		"absolute, authority":      "file:///" + rooted + "/abs3.db",
		"absolute, localhost":      "file://localhost/" + rooted + "/abs4.db",
		"absolute, extra slashes":  "file:////" + rooted + "/abs5.db",
		"absolute, five slashes":   "file://///" + rooted + "/abs6.db",
		"authority that is a name": "file://elsewhere/" + rooted + "/abs7.db",
		"upper case scheme":        "FILE:upper.db",
		"escape of a letter":       "file:%65sc.db",
		"escape of a slash":        "file:sub%2Fesc2.db",
		"escape of a dot":          "file:esc3%2Edb",
		"escape of a dot dot":      "file:sub/%2e%2e/esc4.db",
		"escape of a percent":      "file:esc%255a.db",
		"escape of a NUL":          "file:nul.db%00ignored",
		"escape of a NUL, first":   "file:%00nul2.db",
		"escape, lower case hex":   "file:esc%2fsub.db",
		"bad escape":               "file:bad%zz.db",
		"escape and a bad one":     "file:%65sc5%zz.db",
		"escape, then a lone %":    "file:%65sc6%",
		"one digit":                "file:one%4.db",
		"NUL, then a query":        "file:nul3.db%00x?cache=shared",
		"NUL, then a slash":        "file:sub/%00/x.db",
		"escape of a question":     "file:esc7%3Fx.db",
		"escape of a hash":         "file:esc8%23x.db",
		"own file, escaped":        "file:%73ettings.yaml",
		"own file, escaped, NUL":   "file:%73ettings.yaml%00.x",
		"own file, bad escape":     "file:%2ebap-probe-x%zz",
		"own file, escape, query":  "file:.bap-probe-%31?mode=rwc",
		"own file in a folder":     "file:recording/x%2Edb",
		"own file, three slashes":  "file:///" + filepath.ToSlash(filepath.Join(work, "settings.draft.yaml")),
		"own file, slashes":        "file:////" + strings.TrimPrefix(filepath.ToSlash(filepath.Join(work, "settings.previous.yaml")), "/"),
		"upper case host":          "file://LOCALHOST/" + rooted + "/abs8.db",
		"cut escape":               "file:cut%4",
		"query":                    "file:query.db?cache=shared",
		"query that is memory":     "file:memory.db?mode=memory",
		"query that is read-only":  "file:ro.db?mode=ro",
		"query that is immutable":  "file:immutable.db?immutable=1",
		"query that makes a path":  "file:query2.db?vfs=unix&x=/y/z",
		"fragment":                 "file:frag.db#part",
		"fragment, then query":     "file:frag2.db#part?mode=memory",
		"query, then fragment":     "file:query3.db?cache=shared#part",
		"query with a slash first": "file:?x=/y.db",
		"empty name":               "file:",
		"empty name, authority":    "file://",
		"empty name, slash":        "file:///",
		"trailing dot":             "file:dot.db.",
		"drive and a slash":        "file:/C:/drive.db",
		"drive without a slash":    "file:C:/drive2.db",
		"drive and authority":      "file:///C:/drive3.db",
		"drive and a backslash":    `file:C:\drive4.db`,
		"backslashes":              `file:sub\back.db`,
	}
	labels := make([]string, 0, len(values))
	for label := range values {
		labels = append(labels, label)
	}
	slices.Sort(labels)
	for _, label := range labels {
		value := values[label]
		t.Run(label, func(t *testing.T) {
			before := databaseFilesIn(t, work, other)
			openErr := openAsTheProgramDoes(value)
			var made []string
			for _, p := range databaseFilesIn(t, work, other) {
				if !slices.Contains(before, p) {
					made = append(made, p)
				}
			}
			named := uriFile(value)
			var places []string
			if plainLocalPath(named) {
				places = ownFilesOf(work).placesOf(work, named)
			}
			t.Logf("%q: opens %v (error %v); uriFile says %q, which is %v", value, relativeTo(work, other, made), openErr, named, relativeTo(work, other, places))
			own := ownFilesOf(work)
			for _, file := range made {
				// A name that is not judged (a drive on a system without drives)
				// is no file of the folder the test looks in; the others are the file.
				if plainLocalPath(named) && !slices.ContainsFunc(places, func(p string) bool { return sameName(p, file) }) {
					t.Errorf("%q opens %s, and uriFile says %q", value, file, named)
				}
				// And whatever is opened, if it is one of the program's own files
				// the check says so.
				if own.holds(file) && !own.names(work, named) {
					t.Errorf("%q opens the own file %s, and the check does not refuse it", value, file)
				}
			}
		})
	}
}

// relativeTo writes the paths under the two folders with the folder's name.
func relativeTo(work, other string, paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		switch {
		case within(work, p):
			rel, _ := filepath.Rel(work, p)
			out[i] = "work/" + filepath.ToSlash(rel)
		case within(other, p):
			rel, _ := filepath.Rel(other, p)
			out[i] = "other/" + filepath.ToSlash(rel)
		default:
			out[i] = p
		}
	}
	return out
}
