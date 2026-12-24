package config

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// The program's own files are the ones it keeps in the config folder to run:
// the config file with its draft and previous copy, the login, the sign-in
// tokens, the recording and the files the write probe makes. No path setting may
// name one of them, or lie under one, whether the program reads the path or
// writes it: a setting that writes would let whoever sets it replace the login
// or the config, and one that reads would send it somewhere. This file is the
// one place that lists them; the config check at load and the confinement of
// values written through the API both ask it.

// The names of the files the program keeps beside its config. The program uses
// these constants for the files, so a name cannot be changed there alone.
const (
	AuthFileName      = "auth.json"
	SetupCodeFileName = "setup-code.txt"
	// RecordingFolder holds the recording of messages, with its high-water file.
	RecordingFolder = "recording"
	// ProbePrefix starts the name of a file the write probe makes.
	ProbePrefix = ".bap-probe-"
)

// OwnFileMessage is what a person is told of a path that names one of the
// program's own files. Nothing of the path is in it.
const OwnFileMessage = "This is one of the program's own files. Choose another file."

// ConfigSibling is the path of the file beside the config that is named after
// it: kind "draft" gives config.draft.yaml for config.yaml.
func ConfigSibling(path, kind string) string {
	if path == "" {
		return ""
	}
	dot := strings.LastIndex(path, ".")
	if dot <= strings.LastIndexAny(path, `/\`) {
		return path + "." + kind
	}
	return path[:dot] + "." + kind + path[dot:]
}

// ownFiles are the program's own files for the config folder dir and the config
// file the program was started with.
type ownFiles struct {
	// files are the files, and folders the folders whose every file is one.
	// shortcut: a folder is matched by its name, as written and with links
	// followed, and is not in info, so an 8.3 short name of it (RECORD~1 on
	// Windows) is not found; upgrade by comparing a folder's name with
	// os.SameFile when 8.3 names matter.
	files, folders []string
	// dirs are the folders that hold files by pattern: a probe file, or the
	// temporary file an atomic write makes beside one of the files.
	dirs []string
	// bases are the names of the files, for the temporary files of writes.
	bases []string
	// info are the files that exist, so that a second name for one is found.
	info []os.FileInfo
	// places is what placesOf found for a name: an edit asks for each name many times,
	// and each time takes a look at every folder in it.
	places map[string][]string
}

// ownFilesOf lists the own files for the folder dir. The config file is the one
// the program was started with, wherever it is.
func ownFilesOf(dir string) ownFiles {
	o := ownFiles{places: map[string][]string{}}
	add := func(p string, folder bool) {
		abs, ok := absolute(dir, p)
		if !ok {
			return
		}
		paths := []string{abs}
		if real, ok := resolved(abs); ok && real != abs {
			paths = append(paths, real)
		}
		for _, p := range paths {
			if folder {
				o.folders = append(o.folders, p)
				o.infoUnder(p)
				continue
			}
			o.files = append(o.files, p)
			o.bases = append(o.bases, filepath.Base(p))
			if info, err := os.Stat(p); err == nil {
				o.info = append(o.info, info)
			}
		}
	}
	for _, name := range [...]string{AuthFileName, SetupCodeFileName, core.SignInFile, core.SignInFile + ".lock"} {
		add(filepath.Join(dir, name), false)
	}
	add(filepath.Join(dir, RecordingFolder), true)
	if config := core.ConfigFilePath; config != "" {
		for _, p := range [...]string{config, ConfigSibling(config, "draft"), ConfigSibling(config, "previous")} {
			add(p, false)
		}
	}
	o.dirs = []string{dir}
	if config := core.ConfigFilePath; config != "" {
		o.dirs = append(o.dirs, filepath.Dir(config))
	}
	for i, d := range o.dirs {
		if abs, ok := absolute(dir, d); ok {
			o.dirs[i] = abs
		}
	}
	return o
}

// infoUnder adds the files that are in the folder dir now to the list of files
// that exist, so that a hard link to one of them is found. A folder holds as many
// files as the recording of a few gigabytes, and the walk stops at a limit.
func (o *ownFiles) infoUnder(dir string) {
	const limit = 20000
	seen := 0
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || seen >= limit {
			return filepath.SkipAll
		}
		if seen++; d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				o.info = append(o.info, info)
			}
		}
		return nil
	})
}

// foldCase is p as the file system compares it: without regard to case where
// the system keeps none (Windows and macOS).
func foldCase(p string) string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(p)
	}
	return p
}

func sameName(a, b string) bool { return foldCase(a) == foldCase(b) }

// placesOf is every place the program may open the file the path p names, each
// as it is written and with every link in it followed: beside the config folder
// dir, where the loader and the secrets resolve a relative name, and, for a
// relative name, in the working folder, where the file of a setting that is
// opened with core.BesideConfig is looked for first.
func (o ownFiles) placesOf(dir, p string) (places []string) {
	name := dir + "\x00" + p
	if places, ok := o.places[name]; ok {
		return places
	}
	defer func() { o.places[name] = places }()
	add := func(abs string) {
		places = append(places, abs)
		if real, ok := resolved(abs); ok && real != abs {
			places = append(places, real)
		}
	}
	abs, ok := absolute(dir, p)
	if !ok {
		return nil
	}
	add(abs)
	if p[0] != '/' && p[0] != '\\' && !filepath.IsAbs(p) {
		if cwd, err := filepath.Abs(p); err == nil && cwd != abs {
			add(cwd)
		}
	}
	return places
}

// uriFile is the file a path setting's value opens. SQLite reads a value that
// starts with "file:" (in lower case) as a URI (see core.BesideConfig and
// core.SqliteDSN), and this follows how it does so, as the table test
// TestURIFileIsTheFileTheProgramOpens proves with the program's own opener: the
// name ends at the first ? or #; an empty or "localhost" host is skipped, and
// with any other the URI opens nothing; each %XX is the byte it stands for, a %
// that is not followed by two hex digits is a % and a %00 ends the name; a
// relative name is taken from the working folder. Any other value is the file it
// names. A URI with another host is returned as written, as SQLite cannot open it.
//
// shortcut: on Windows, several slashes in front of a name (file:////server/share)
// are left as they are, which names a share and is not looked at (see
// plainLocalPath), as a plain share name is not; upgrade by refusing them at
// load if shares ever matter to the own files.
func uriFile(value string) string {
	rest, ok := strings.CutPrefix(value, "file:")
	if !ok {
		return value
	}
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	if after, ok := strings.CutPrefix(rest, "//"); ok {
		host, path, _ := strings.Cut(after, "/")
		if host != "" && host != "localhost" {
			return value
		}
		// The name starts at the slash that ends the host. A system that reads
		// any number of slashes as one is given one.
		rest = "/" + path
		if runtime.GOOS != "windows" {
			rest = "/" + strings.TrimLeft(path, "/")
		}
	}
	rest = unescapeURI(rest)
	// A drive path in a URI is /C:/dir/file.
	if runtime.GOOS == "windows" && len(rest) >= 3 && rest[0] == '/' && rest[2] == ':' {
		rest = rest[1:]
	}
	return rest
}

// unescapeURI reads the %XX of the path of a URI as SQLite does.
func unescapeURI(path string) string {
	hex := func(c byte) (byte, bool) {
		switch {
		case c >= '0' && c <= '9':
			return c - '0', true
		case c >= 'a' && c <= 'f':
			return c - 'a' + 10, true
		case c >= 'A' && c <= 'F':
			return c - 'A' + 10, true
		}
		return 0, false
	}
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		if path[i] == '%' && i+2 < len(path) {
			hi, okHi := hex(path[i+1])
			lo, okLo := hex(path[i+2])
			if okHi && okLo {
				if octet := hi<<4 | lo; octet != 0 {
					b.WriteByte(octet)
					i += 2
					continue
				}
				return b.String()
			}
		}
		b.WriteByte(path[i])
	}
	return b.String()
}

// names tells whether the value p of a path setting names one of the own files,
// or lies under one: its path cleaned and absolute, with every link in it
// followed, so that a link to one of them is refused too. A relative name is
// judged in both the places the program looks for it (see placesOf). A name that
// is a share or a device is not looked at (see plainLocalPath).
func (o ownFiles) names(dir, p string) bool {
	if !plainLocalPath(p) {
		return false
	}
	places := o.placesOf(dir, p)
	for _, c := range places {
		if o.holds(c) {
			return true
		}
	}
	// A second name for a file (a hard link) is the file.
	for _, c := range places {
		if info, err := os.Stat(c); err == nil {
			for _, own := range o.info {
				if os.SameFile(info, own) {
					return true
				}
			}
		}
	}
	return false
}

// holds tells whether the cleaned absolute path c is an own file, lies under
// one, or is a file that a probe or an atomic write of one of them makes.
func (o ownFiles) holds(c string) bool {
	for _, f := range o.files {
		if sameName(c, f) {
			return true
		}
	}
	for _, f := range o.folders {
		if within(foldCase(f), foldCase(c)) {
			return true
		}
	}
	name, parent := filepath.Base(c), filepath.Dir(c)
	for _, d := range o.dirs {
		if !sameName(parent, d) {
			continue
		}
		if strings.HasPrefix(foldCase(name), ProbePrefix) {
			return true
		}
		for _, base := range o.bases {
			// What core.WriteAtomic makes beside a file while it writes it.
			if strings.HasPrefix(foldCase(name), foldCase("."+base+".")) && strings.HasSuffix(foldCase(name), ".tmp") {
				return true
			}
		}
	}
	return false
}

// pathSettingValues calls visit with the config path and the value of every
// non-empty path setting of c: a setting tagged path:"true", of any kind, in any
// list item. The path is the setting's keys and list positions from 0.
func pathSettingValues(c *Config, visit func(path []any, value string)) {
	walkConfig(c, nil, visit)
}

// walkConfig walks the settings of c as pathSettingValues does. before, if it is
// not nil, is called with every struct and its path first, and says by true that
// it has dealt with the struct, which is then not walked into.
func walkConfig(c *Config, before func(path []any, v reflect.Value) bool, visit func(path []any, value string)) {
	var walk func(v reflect.Value, where string, path []any)
	walk = func(v reflect.Value, where string, path []any) {
		for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
			if v.IsNil() {
				return
			}
			v = v.Elem()
		}
		switch v.Kind() {
		case reflect.Struct:
			if before != nil && before(path, v) {
				return
			}
			t := v.Type()
			where = typeKey(t, where)
			for _, m := range members(t, where) {
				field := v.FieldByIndex(m.Index)
				at := append(slicesClip(path), m.Name)
				if m.Field.Tag.Get("path") == "true" {
					walkText(field, at, visit)
					continue
				}
				walk(field, m.child(), at)
			}
		case reflect.Slice, reflect.Array:
			for i := range v.Len() {
				walk(v.Index(i), where, append(slicesClip(path), i))
			}
		case reflect.Map:
			for _, k := range v.MapKeys() {
				walk(v.MapIndex(k), where, append(slicesClip(path), k.String()))
			}
		}
	}
	walk(reflect.ValueOf(c).Elem(), "", nil)
}

// walkText calls visit for the text a path setting holds: one value, or each of a
// list or map of them.
func walkText(v reflect.Value, path []any, visit func(path []any, value string)) {
	switch v.Kind() {
	case reflect.String:
		if v.String() != "" {
			visit(path, v.String())
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			walkText(v.Index(i), append(slicesClip(path), i), visit)
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			walkText(v.MapIndex(k), append(slicesClip(path), k.String()), visit)
		}
	case reflect.Pointer:
		if !v.IsNil() {
			walkText(v.Elem(), path, visit)
		}
	}
}

// checkOwnFiles is an error line for every path setting of c that names one of
// the program's own files. dir is the config folder, and own those files, nil when they
// are not worked out yet.
func checkOwnFiles(c *Config, dir string, own *ownFiles) (errs []error) {
	pathSettingValues(c, func(path []any, value string) {
		if own == nil {
			o := ownFilesOf(dir)
			own = &o
		}
		if own.names(dir, uriFile(value)) {
			errs = append(errs, &ownFileError{setting: settingWords(path)})
		}
	})
	// A name that is made of two settings is no setting's value: the files the
	// program writes are judged too.
	for _, t := range writeTargets(c) {
		if !t.derived {
			continue
		}
		if own == nil {
			o := ownFilesOf(dir)
			own = &o
		}
		if slices.ContainsFunc(t.names, func(name string) bool { return own.names(dir, name) }) {
			errs = append(errs, &ownFileError{setting: settingWords(t.paths[0])})
		}
	}
	return errs
}

// ownFileError is a path setting that names one of the program's own files.
type ownFileError struct{ setting string }

func (e *ownFileError) Error() string { return e.setting + ": " + OwnFileMessage }

// settingWords names a setting by its path, with the list positions counted from
// 1 as the other check lines count: "Steps 2 Send JSONLines Path".
func settingWords(path []any) string {
	var parts []string
	for i, part := range path {
		switch p := part.(type) {
		case int:
			parts = append(parts, strconv.Itoa(p+1))
		default:
			if i == 0 && strings.EqualFold(fmt.Sprint(p), "ACARSProcessorSettings") {
				continue
			}
			parts = append(parts, fmt.Sprint(p))
		}
	}
	return strings.Join(parts, " ")
}
