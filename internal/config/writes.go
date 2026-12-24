package config

import (
	"os"
	"reflect"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
)

// What a request may make the program write. A setting tagged writes:"true" is
// one that makes the program create, append to or replace a file. The file it
// replaces is judged, not the text of the setting: a watchlist keeps its list
// under a name made of its CacheFile and a mark of its URL, and a database
// setting names no file at all when the database is off. So the files are worked
// out from a whole config, as the program would work them out, once for the
// running config and once for what the request makes of the draft.

// writeTarget is a file the program writes for a config, and what makes its name.
type writeTarget struct {
	// names are the file and any file kept with it, as written: relative names
	// start at the config folder (see placesOf).
	names []string
	// paths are the settings that make the program write the names: a person who
	// changes any of them moves the file, or starts it. The first holds the name,
	// unless the names are derived.
	paths [][]any
	// derived says the names are made of more than one setting, so that no
	// setting's value is one of them.
	derived bool
	// kind is the kind of setting that writes the file, and so the way it is
	// written: a file one kind of setting appends to is not one another may name.
	kind string
	// unresolved says a secret file decides the name. A check reads no secret
	// file, so the name is worked out from the text of the setting and is not
	// known to be the file the program writes.
	unresolved bool
}

// writeTargets is every file the program will write for c, after its defaults.
//
// shortcut: the reference data the program downloads into
// ReferenceDataDirectory is not among them. Those names end in fixed words
// after a mark of the address, so a request can only aim at a file the program
// itself would have made; judge them here, through one function of the dataset
// code, if a request can ever choose more of such a name.
func writeTargets(c *Config) (targets []writeTarget) {
	walkConfig(c, func(path []any, v reflect.Value) bool {
		if v.Type() != reflect.TypeFor[annotators.WatchlistAnnotator]() {
			return false
		}
		// The annotator says what it writes, and its settings are no more than that.
		w := v.Interface().(annotators.WatchlistAnnotator)
		made := [][]any{append(slicesClip(path), "CacheFile"), append(slicesClip(path), "URL")}
		// The list comes first, then the mark kept beside it (see Written). They are
		// written in different ways, so one is not a name the other may take.
		for i, name := range w.Written() {
			kind := "watchlist"
			if i > 0 {
				kind = "watchlist.etag"
			}
			targets = append(targets, writeTarget{names: []string{name}, derived: true, kind: kind, unresolved: strings.HasPrefix(w.URL, secretFilePrefix), paths: made})
		}
		return true
	}, func(path []any, value string) {
		if pl, err := placeOf(path); err != nil || !pl.writes {
			return
		}
		made := [][]any{path}
		if settingOf(path) == "acarsprocessorsettings.database.sqlitedatabasepath" {
			if !databaseIsSQLiteFile(c, value) {
				return
			}
			// Turning the database on, or to SQLite, makes the program write the file
			// as much as naming it does (see databaseIsSQLiteFile).
			beside := path[:len(path)-1]
			made = append(made, append(slicesClip(beside), "Enabled"), append(slicesClip(beside), "Type"))
		}
		targets = append(targets, writeTarget{names: []string{uriFile(value)}, kind: settingOf(path), paths: made})
	})
	return targets
}

// databaseIsSQLiteFile tells whether the program opens the SQLite file value, as
// core.InitSQLite does: the database is on and is a SQLite one, and the path is
// not memory.
func databaseIsSQLiteFile(c *Config, value string) bool {
	d := &c.ACARSProcessorSettings.Database
	return d.Enabled && (d.Type == "" || d.Type == "sqlite") && value != ":memory:"
}

// writtenFiles are the files the running config has the program write, as
// placesOf gives them and in the case the file system compares them, each with
// the kinds of setting that write it.
func writtenFiles(running []byte, dir string, own ownFiles) map[string]map[string]bool {
	files := map[string]map[string]bool{}
	loaded, _, _ := viewParse(running, dir, &own)
	for _, t := range writeTargets(&loaded.Config) {
		for _, name := range t.names {
			for _, p := range own.placesOf(dir, name) {
				at := foldCase(p)
				if files[at] == nil {
					files[at] = map[string]bool{}
				}
				files[at][t.writtenKind()] = true
			}
		}
	}
	return files
}

// writtenKind is the kind that tells a file the running config writes from one a
// draft names. For a name worked out from a secret file it also holds the names,
// so that only the very same text matches.
func (t writeTarget) writtenKind() string {
	if t.unresolved {
		return t.kind + "\x00" + strings.Join(t.names, "\x00")
	}
	return t.kind
}

// blame says which op, and which of paths, made a name: the last op that set one
// of them, or else the last that wrote something around them (a step, say).
func blame(ops []Op, paths [][]any) (int, []any) {
	for i := len(ops) - 1; i >= 0; i-- {
		key := opSetting(ops[i].Path)
		for _, p := range paths {
			if settingOf(p) == key {
				return i, p
			}
		}
	}
	for i := len(ops) - 1; i >= 0; i-- {
		key := opSetting(ops[i].Path)
		for _, p := range paths {
			if at := settingOf(p); key == "" || strings.HasPrefix(at, key+".") || strings.HasPrefix(at, key+"[]") {
				return i, p
			}
		}
	}
	return max(len(ops)-1, 0), paths[len(paths)-1]
}

// opSetting is settingOf for the path of an op, whose list positions may be any
// kind of number.
func opSetting(path []any) string {
	own := make([]any, len(path))
	for i, part := range path {
		switch part.(type) {
		case string:
			own[i] = part
		default:
			own[i] = 0
		}
	}
	return settingOf(own)
}

// checkWrites refuses the draft data an edit makes when the program would write
// to one of the program's own files, or, unless the sender proved who they are,
// to a file that exists and that the running config does not write already.
//
// A file the draft already wrote before this request (before, nil when there was
// no draft) is no news either, the same way, so that it need not be confirmed again
// by every later edit. A session may have named one that did not exist, without the
// password: when the owner makes that file later, no edit and no Apply asks about
// it, and the program writes to it. It is a file of the config folder, and none of
// the program's own. What the request adds or changes is judged as ever.
func checkWrites(running, before, data []byte, dir string, ops []Op, own ownFiles, confirmed bool) error {
	draft, _, _ := viewParse(data, dir, &own)
	already := writtenFiles(running, dir, own)
	if before != nil {
		for file, kinds := range writtenFiles(before, dir, own) {
			if already[file] == nil {
				already[file] = map[string]bool{}
			}
			for kind := range kinds {
				already[file][kind] = true
			}
		}
	}
	for _, t := range writeTargets(&draft.Config) {
		index, path := blame(ops, t.paths)
		if !t.derived {
			// The op is the one that made the program write the file; the setting is
			// the one that holds its name, where another name can be chosen.
			path = t.paths[0]
		}
		for _, name := range t.names {
			if own.names(dir, name) {
				return &OutsideError{Index: index, Path: path, Own: true}
			}
		}
		if confirmed {
			continue
		}
		for _, name := range t.names {
			if t.unresolved && !own.writtenAlready(dir, name, already, t.writtenKind()) {
				return &ExistsError{Index: index, Path: path, Unchecked: true}
			}
			if own.existsNew(dir, name, already, t.writtenKind()) {
				return &ExistsError{Index: index, Path: path}
			}
		}
	}
	return nil
}

// writtenAlready tells whether the running config writes the file name through a
// setting of the kind.
func (o ownFiles) writtenAlready(dir, name string, already map[string]map[string]bool, kind string) bool {
	if !plainLocalPath(name) {
		return false
	}
	for _, place := range o.placesOf(dir, name) {
		if already[foldCase(place)][kind] {
			return true
		}
	}
	return false
}

// existsNew tells whether the file name is there, in any of the places the
// program looks for it, where the running config does not write it already
// through a setting of the same kind. Each place is judged by itself: a relative
// name is opened in the working folder when a file is there (core.BesideConfig),
// so a file there is not covered by one the running config writes in the config
// folder.
func (o ownFiles) existsNew(dir, name string, already map[string]map[string]bool, kind string) bool {
	if !plainLocalPath(name) {
		return false
	}
	for _, place := range o.placesOf(dir, name) {
		if already[foldCase(place)][kind] {
			continue
		}
		// The same file by another spelling, such as a working folder reached
		// through a link, is the file the running config writes.
		if real, ok := resolved(place); ok && already[foldCase(real)][kind] {
			continue
		}
		if _, err := os.Stat(place); err == nil {
			return true
		}
	}
	return false
}
