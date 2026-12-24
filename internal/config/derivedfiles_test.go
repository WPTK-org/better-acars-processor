package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

var (
	watchCache = []any{"Steps", 0, "Annotate", "Watchlist", "CacheFile"}
	watchURL   = []any{"Steps", 0, "Annotate", "Watchlist", "URL"}
	watchHours = []any{"Steps", 0, "Annotate", "Watchlist", "RefreshHours"}
)

const (
	urlOne = "https://lists.example.test/one.csv"
	urlTwo = "https://lists.example.test/two.csv"
)

// derivedName is the name the watchlist keeps a downloaded list under, worked out
// here from the rule in the setting's own words: the stem, a dash, the first 4
// bytes (8 hex digits) of the SHA-256 of the address, and the extension.
func derivedName(cache, address string) string {
	ext := filepath.Ext(cache)
	sum := sha256.Sum256([]byte(address))
	return strings.TrimSuffix(cache, ext) + "-" + hex.EncodeToString(sum[:4]) + ext
}

// watchlistConfig is a config with one step holding a watchlist with the lines given.
func watchlistConfig(lines ...string) []byte {
	return []byte("Steps:\n  - Annotate:\n      Watchlist:\n        " + strings.Join(lines, "\n        ") + "\n")
}

// setOps is one set op for each path and value.
func setOps(pairs ...any) []Op {
	var ops []Op
	for i := 0; i < len(pairs); i += 2 {
		ops = append(ops, Op{Op: "set", Path: pairs[i].([]any), Value: pairs[i+1]})
	}
	return ops
}

func wantExists(t *testing.T, err error, at []any, what string) {
	t.Helper()
	var exists *ExistsError
	if !errors.As(err, &exists) {
		t.Errorf("%s: not refused as an existing file: %v", what, err)
		return
	}
	if pathText(exists.Path) != pathText(at) || exists.Error() != ExistsMessage {
		t.Errorf("%s: the refusal is %+v, want the setting %s", what, exists, pathText(at))
	}
}

// The watchlist writes <stem>-<mark of the address><ext>, whatever the name it is
// given, and a session that picks the stem, the extension and the address picks
// the file it replaces. The file that is written is the one judged.
func TestWatchlistDerivedFileMayNotExist(t *testing.T) {
	dir, _ := ownLayout(t)
	backup := existingFile(t, dir, derivedName("messages.db", urlTwo))
	// A dated copy is such a name, since eight decimal digits are hex digits.
	dated := existingFile(t, dir, "messages-20261201.db")

	for label, c := range map[string]struct {
		running string
		ops     []Op
		at      []any
	}{
		"CacheFile op, address in place": {"URL: " + urlTwo, setOps(watchCache, "messages.db"), watchCache},
		"URL op, name in place":          {"CacheFile: messages.db", setOps(watchURL, urlTwo), watchURL},
		"both, the address last":         {"RefreshHours: 24", setOps(watchCache, "messages.db", watchURL, urlTwo), watchURL},
		"both, the name last":            {"RefreshHours: 24", setOps(watchURL, urlTwo, watchCache, "messages.db"), watchCache},
	} {
		t.Run(label, func(t *testing.T) {
			running := watchlistConfig(c.running)
			edit, err := ApplyOpsConfirmed(running, nil, nil, c.ops, dir, false)
			wantExists(t, err, c.at, label)
			if edit != nil {
				t.Error("an edit came back with the refusal")
			}
			// With the password it stands, and a name that is not there yet needs none.
			if _, err := ApplyOpsConfirmed(running, nil, nil, c.ops, dir, true); err != nil {
				t.Errorf("refused with the password: %v", err)
			}
		})
	}

	// A mark that is any wanted eight digits is no way round it: the file named for
	// a mark is judged by its name, not by how the mark came to be.
	if got := derivedName("messages.db", urlTwo); got != backup {
		t.Fatalf("derivedName: %s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, dated)); err != nil {
		t.Fatal(err)
	}

	// A new derived name needs nothing.
	for _, ops := range [][]Op{setOps(watchCache, "fresh.db"), setOps(watchURL, "https://lists.example.test/three.csv")} {
		if _, err := ApplyOpsConfirmed(watchlistConfig("CacheFile: messages.db"), nil, nil, ops, dir, false); err != nil {
			t.Errorf("a new derived name is refused: %v", err)
		}
	}
}

// The file the running config already writes is no news to it, when another
// setting of the step changes, and so is a file that only the draft holds.
func TestWatchlistDerivedFileTheRunningConfigWrites(t *testing.T) {
	dir, _ := ownLayout(t)
	existingFile(t, dir, derivedName("messages.db", urlTwo))
	running := watchlistConfig("CacheFile: messages.db", "URL: "+urlTwo)
	for _, ops := range [][]Op{setOps(watchHours, 24), setOps(watchCache, "messages.db"), setOps(watchURL, urlTwo)} {
		if _, err := ApplyOpsConfirmed(running, nil, nil, ops, dir, false); err != nil {
			t.Errorf("the file the running config writes is refused: %v", err)
		}
	}
	// A reference that stands for the same address is the same file.
	t.Setenv("MADE_UP_LIST_URL", urlTwo)
	if _, err := ApplyOpsConfirmed(running, nil, nil, setOps(watchURL, "${MADE_UP_LIST_URL}"), dir, true); err != nil {
		t.Errorf("a reference to the same address: %v", err)
	}
}

// A watchlist with a Path and no address downloads nothing, so no name is written.
func TestWatchlistWithAPathWritesNothing(t *testing.T) {
	dir, _ := ownLayout(t)
	existingFile(t, dir, "list.csv")
	existingFile(t, dir, "messages.db")
	running := watchlistConfig("Path: list.csv")
	for _, ops := range [][]Op{setOps(watchCache, "messages.db"), setOps(watchHours, 24), setOps(watchCache, "list.csv")} {
		if _, err := ApplyOpsConfirmed(running, nil, nil, ops, dir, false); err != nil {
			t.Errorf("a watchlist that writes nothing is judged: %v", err)
		}
	}
	if got := writtenFiles(running, dir, ownFilesOf(dir)); len(got) != 0 {
		t.Errorf("the running config writes %v", got)
	}
}

// The derived name is one of the program's own files: refused with or without the
// password, by an op on the name or on the address, and by the check at load.
func TestWatchlistDerivedFileIsNoOwnFile(t *testing.T) {
	dir, _ := ownLayout(t)
	core.ConfigFilePath = filepath.Join(dir, derivedName("cfg.yaml", urlOne))
	running := watchlistConfig("RefreshHours: 24")
	for label, ops := range map[string][]Op{
		"CacheFile then URL": setOps(watchCache, "cfg.yaml", watchURL, urlOne),
		"URL then CacheFile": setOps(watchURL, urlOne, watchCache, "cfg.yaml"),
	} {
		for _, confirmed := range []bool{false, true} {
			wantOwn(t, errOf(ApplyOpsConfirmed(running, nil, nil, ops, dir, confirmed)), label)
		}
	}
	// The name given alone is no own file, and a different address is another file.
	for _, ops := range [][]Op{setOps(watchCache, "cfg.yaml"), setOps(watchCache, "cfg.yaml", watchURL, urlTwo)} {
		if _, err := ApplyOpsConfirmed(running, nil, nil, ops, dir, false); err != nil {
			t.Errorf("refused: %v", err)
		}
	}
	// The check at load.
	if line := checkSays(t, watchlistConfig("CacheFile: cfg.yaml", "URL: "+urlOne), dir); !strings.Contains(line, "Steps 1 Annotate Watchlist") {
		t.Errorf("the check says %q", line)
	}
	if line := checkSays(t, watchlistConfig("CacheFile: cfg.yaml", "URL: "+urlTwo), dir); line != "" {
		t.Errorf("the check refuses another address: %s", line)
	}
	// The ETag the download is kept with is written beside the list.
	core.ConfigFilePath = filepath.Join(dir, derivedName("cfg.yaml", urlOne)+".etag")
	wantOwn(t, errOf(ApplyOpsConfirmed(running, nil, nil, setOps(watchCache, "cfg.yaml", watchURL, urlOne), dir, true)), "the ETag file")
}

// What the program writes without the file saying so, and what it does not.
func TestWrittenFilesOfTheRunningConfig(t *testing.T) {
	dir, _ := ownLayout(t)
	has := func(running, name string) bool {
		return len(writtenFiles([]byte(running), dir, ownFilesOf(dir))[foldCase(filepath.Join(dir, name))]) > 0
	}
	for label, c := range map[string]struct {
		running, name string
		want          bool
	}{
		"default database, enabled":         {"ACARSProcessorSettings:\n  Database: {Enabled: true}\n", "messages.db", true},
		"default database, not enabled":     {"ACARSProcessorSettings:\n  Database: {Enabled: false}\n", "messages.db", false},
		"default database, mariadb":         {"ACARSProcessorSettings:\n  Database: {Enabled: true, Type: mariadb, ConnectionString: 'u:p@tcp(127.0.0.1:3306)/d'}\n", "messages.db", false},
		"named database, enabled":           {"ACARSProcessorSettings:\n  Database: {Enabled: true, SQLiteDatabasePath: a.db}\n", "a.db", true},
		"named database, not enabled":       {"ACARSProcessorSettings:\n  Database: {SQLiteDatabasePath: a.db}\n", "a.db", false},
		"named database, mariadb":           {"ACARSProcessorSettings:\n  Database: {Enabled: true, Type: mariadb, SQLiteDatabasePath: a.db, ConnectionString: 'u:p@tcp(127.0.0.1:3306)/d'}\n", "a.db", false},
		"database in a URI":                 {"ACARSProcessorSettings:\n  Database: {Enabled: true, SQLiteDatabasePath: 'file:a.db?mode=rwc'}\n", "a.db", true},
		"database in memory":                {"ACARSProcessorSettings:\n  Database: {Enabled: true, SQLiteDatabasePath: ':memory:'}\n", ":memory:", false},
		"JSON Lines file":                   {"Steps:\n  - Send: {JSONLines: {Path: out.jsonl}}\n", "out.jsonl", true},
		"JSON Lines has no default file":    {"Steps:\n  - Send: {JSONLines: {Path: out.jsonl}}\n", "messages.jsonl", false},
		"a watchlist's list":                {"Steps:\n  - Annotate: {Watchlist: {URL: " + urlOne + "}}\n", derivedName("plane-alert-db.csv", urlOne), true},
		"a watchlist's ETag":                {"Steps:\n  - Annotate: {Watchlist: {URL: " + urlOne + "}}\n", derivedName("plane-alert-db.csv", urlOne) + ".etag", true},
		"a watchlist's name alone":          {"Steps:\n  - Annotate: {Watchlist: {URL: " + urlOne + "}}\n", "plane-alert-db.csv", false},
		"a watchlist read from a path":      {"Steps:\n  - Annotate: {Watchlist: {Path: list.csv}}\n", "list.csv", false},
		"a watchlist with no address":       {"Steps:\n  - Annotate: {Watchlist: {CacheFile: list.csv}}\n", "list.csv", false},
		"a key file the program only reads": {"Steps:\n  - Filter: {LLM: {APIKeyFile: key.txt}}\n", "key.txt", false},
	} {
		if got := has(c.running, c.name); got != c.want {
			t.Errorf("%s: %s written is %v, want %v", label, c.name, got, c.want)
		}
	}
}

// A Path and an address together is no config the program loads, so it writes no
// file: the list the owner keeps is not judged while they move to a download.
func TestWatchlistPathWithAnAddressWritesNothing(t *testing.T) {
	dir, _ := ownLayout(t)
	existingFile(t, dir, "mylist.csv")
	running := watchlistConfig("Path: mylist.csv")
	if _, err := ApplyOpsConfirmed(running, nil, nil, setOps(watchURL, urlOne), dir, false); err != nil {
		t.Errorf("setting the address with the Path still set: %v", err)
	}
	if got := (annotators.WatchlistAnnotator{Path: "mylist.csv", URL: urlOne}).Written(); got != nil {
		t.Errorf("a Path and an address write %v", got)
	}
}

// An address held in a secret file decides a name no check can work out, so a
// name that is new is judged with the password, and the one held is left alone.
func TestWatchlistAddressInASecretFile(t *testing.T) {
	dir, _ := ownLayout(t)
	running := watchlistConfig("CacheFile: alerts.csv", "URL: file:url.txt")
	if _, err := ApplyOpsConfirmed(running, nil, nil, setOps(watchHours, 24), dir, false); err != nil {
		t.Errorf("a change beside the held address: %v", err)
	}
	if _, err := ApplyOpsConfirmed(running, nil, nil, setOps(watchCache, "other.csv"), dir, false); !errors.As(err, new(*ExistsError)) {
		t.Errorf("a new name from a held address without the password: %v", err)
	}
	if _, err := ApplyOpsConfirmed(running, nil, nil, setOps(watchCache, "other.csv"), dir, true); err != nil {
		t.Errorf("with the password: %v", err)
	}
}
