package config

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

// existsAt is the op and the setting a refusal names, or -1 when err is no such refusal.
func existsAt(err error) (int, []any) {
	var exists *ExistsError
	if !errors.As(err, &exists) {
		return -1, nil
	}
	return exists.Index, exists.Path
}

// The program opens a relative name in the working folder first when a file is
// there (core.BesideConfig). That file is judged, also when the running config
// writes a file of the same name in the config folder.
func TestRelativeNameIsJudgedWhereTheProgramOpensIt(t *testing.T) {
	dir, _ := ownLayout(t)
	work := t.TempDir()
	if real, err := filepath.EvalSymlinks(work); err == nil {
		work = real
	}
	t.Chdir(work)
	existingFile(t, work, "out.jsonl")
	step := ops2(`{"op":"insertStep","index":1,"step":{"Send":{"JSONLines":{"Path":"out.jsonl"}}}}`)

	// The running config names the file in the config folder whole: the one in
	// the working folder is not a file it writes.
	whole := "Steps:\n  - Send: {JSONLines: {Path: '" + filepath.Join(dir, "out.jsonl") + "'}}\n"
	if index, path := existsAt(errOf(ApplyOpsConfirmed([]byte(whole), nil, nil, step, dir, false))); index != 0 || !reflect.DeepEqual(path, []any{"Steps", 1, "Send", "JSONLines", "Path"}) {
		t.Errorf("a file in the working folder that the running config does not write: op %d at %v", index, path)
	}
	if _, err := ApplyOpsConfirmed([]byte(whole), nil, nil, step, dir, true); err != nil {
		t.Errorf("with the password: %v", err)
	}
	// The running config names it the same way: it writes that file already.
	same := "Steps:\n  - Send: {JSONLines: {Path: out.jsonl}}\n"
	if _, err := ApplyOpsConfirmed([]byte(same), nil, nil, step, dir, false); err != nil {
		t.Errorf("a file the running config writes by the same name: %v", err)
	}
}

// A refusal names the op that made the program write the file, and the setting
// that holds the name: a person is told to choose another name there.
func TestExistsNamesTheOpAndTheSettingOfTheName(t *testing.T) {
	dir, _ := ownLayout(t)
	existingFile(t, dir, "messages.db")
	existingFile(t, dir, "old.db")
	off := "ACARSProcessorSettings:\n  Database: {Enabled: false}\nSteps:\n  - Filter: {Builtin: {HasText: true}}\n"
	other := []any{"Steps", 0, "Filter", "Builtin", "HasText"}
	databaseType := []any{"ACARSProcessorSettings", "Database", "Type"}
	for label, c := range map[string]struct {
		running string
		ops     []Op
		index   int
	}{
		"the database is turned on":                     {off, setOps(databaseEnabled, true), 0},
		"turned on, then another setting":               {off, setOps(databaseEnabled, true, other, false), 0},
		"the name, then turned on":                      {off, setOps(databasePath, "old.db", databaseEnabled, true), 1},
		"turned on, then the name":                      {off, setOps(databaseEnabled, true, databasePath, "old.db"), 1},
		"another setting, then turned on":               {off, setOps(other, false, databaseEnabled, true), 1},
		"the kind of database changes to one in a file": {"ACARSProcessorSettings:\n  Database: {Enabled: true, Type: mariadb}\nSteps:\n  - Filter: {Builtin: {HasText: true}}\n", setOps(databaseType, "sqlite", other, false), 0},
	} {
		index, path := existsAt(errOf(ApplyOpsConfirmed([]byte(c.running), nil, nil, c.ops, dir, false)))
		if index != c.index || !reflect.DeepEqual(path, databasePath) {
			t.Errorf("%s: op %d at %v, want op %d at %v", label, index, path, c.index, databasePath)
		}
	}
}

// One kind of file is not another's, whichever way round, and the list a
// watchlist keeps is not the mark it keeps beside it.
func TestOneKindOfFileIsNotAnothers(t *testing.T) {
	dir, _ := ownLayout(t)
	existingFile(t, dir, "out.jsonl")
	// The database moves onto the file a JSON Lines step writes.
	lines := "Steps:\n  - Send: {JSONLines: {Path: out.jsonl}}\n"
	onto := setOps(databasePath, "out.jsonl", databaseEnabled, true)
	if index, path := existsAt(errOf(ApplyOpsConfirmed([]byte(lines), nil, nil, onto, dir, false))); index != 1 || !reflect.DeepEqual(path, databasePath) {
		t.Errorf("the database on a running JSON Lines file: op %d at %v", index, path)
	}
	if _, err := ApplyOpsConfirmed([]byte(lines), nil, nil, onto, dir, true); err != nil {
		t.Errorf("with the password: %v", err)
	}
	// A JSON Lines step moves onto the list a watchlist keeps, and onto its mark.
	list := derivedName("alerts.csv", urlOne)
	existingFile(t, dir, list)
	existingFile(t, dir, list+".etag")
	watch := string(watchlistConfig("CacheFile: alerts.csv", "URL: "+urlOne))
	for _, name := range []string{list, list + ".etag"} {
		step := ops2(`{"op":"insertStep","index":1,"step":{"Send":{"JSONLines":{"Path":"` + name + `"}}}}`)
		if index, path := existsAt(errOf(ApplyOpsConfirmed([]byte(watch), nil, nil, step, dir, false))); index != 0 || !reflect.DeepEqual(path, []any{"Steps", 1, "Send", "JSONLines", "Path"}) {
			t.Errorf("a JSON Lines file on a watchlist's %s: op %d at %v", name, index, path)
		}
	}
	// A second watchlist whose list would be the first one's mark.
	bare := string(watchlistConfig("CacheFile: alerts", "URL: "+urlOne))
	existingFile(t, dir, derivedName("alerts", urlOne)+".etag")
	second := ops2(`{"op":"insertStep","index":1,"step":{"Annotate":{"Watchlist":{"CacheFile":"alerts.etag","URL":"` + urlOne + `"}}}}`)
	if derivedName("alerts.etag", urlOne) != derivedName("alerts", urlOne)+".etag" {
		t.Fatal("the made-up names do not make the case")
	}
	if index, _ := existsAt(errOf(ApplyOpsConfirmed([]byte(bare), nil, nil, second, dir, false))); index != 0 {
		t.Errorf("a watchlist whose list is another's mark: op %d", index)
	}
	// The same watchlist a second time writes the same files the same way.
	again := ops2(`{"op":"insertStep","index":1,"step":{"Annotate":{"Watchlist":{"CacheFile":"alerts","URL":"` + urlOne + `"}}}}`)
	existingFile(t, dir, derivedName("alerts", urlOne))
	if _, err := ApplyOpsConfirmed([]byte(bare), nil, nil, again, dir, false); err != nil {
		t.Errorf("the same list a second time: %v", err)
	}
}

// A name that an address in a secret file decides cannot be checked: the
// refusal says so, and not that a file exists.
func TestUncheckedNameSaysWhy(t *testing.T) {
	dir, _ := ownLayout(t)
	running := watchlistConfig("CacheFile: alerts.csv", "URL: file:url.txt")
	err := errOf(ApplyOpsConfirmed(running, nil, nil, setOps(watchCache, "other.csv"), dir, false))
	var exists *ExistsError
	if !errors.As(err, &exists) || exists.Error() != UncheckedMessage || exists.Index != 0 || !reflect.DeepEqual(exists.Path, watchCache) {
		t.Errorf("a new name from an address in a secret file: %v", err)
	}
	if !errors.As(errOf(ApplyOpsConfirmed([]byte("Steps:\n  - Send: {JSONLines: {Path: other.jsonl}}\n"), nil, nil, setOps([]any{"Steps", 0, "Send", "JSONLines", "Path"}, existingFile(t, dir, "there.jsonl")), dir, false)), &exists) || exists.Error() != ExistsMessage {
		t.Errorf("a file that exists: %v", err)
	}
}

// A working folder reached through a link names the same files by another
// spelling: the file the running config writes is no news by that one either.
func TestWorkingFolderThroughALinkIsTheSameFile(t *testing.T) {
	dir, _ := ownLayout(t)
	link := filepath.Join(t.TempDir(), "link")
	if !makeLink(t, dir, link) {
		t.Skip("no link can be made here")
	}
	t.Chdir(link)
	existingFile(t, dir, "out.jsonl")
	existingFile(t, dir, "other.jsonl")
	whole := "Steps:\n  - Send: {JSONLines: {Path: '" + filepath.Join(dir, "out.jsonl") + "'}}\n"
	step := ops2(`{"op":"insertStep","index":1,"step":{"Send":{"JSONLines":{"Path":"out.jsonl"}}}}`)
	if _, err := ApplyOpsConfirmed([]byte(whole), nil, nil, step, dir, false); err != nil {
		t.Errorf("the file the running config writes, named from a linked working folder: %v", err)
	}
	// Another file that is there is still one the running config does not write.
	step = ops2(`{"op":"insertStep","index":1,"step":{"Send":{"JSONLines":{"Path":"other.jsonl"}}}}`)
	if index, _ := existsAt(errOf(ApplyOpsConfirmed([]byte(whole), nil, nil, step, dir, false))); index != 0 {
		t.Errorf("another existing file from a linked working folder: op %d", index)
	}
}
