package config

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"unicode"

	"gomodules.xyz/envsubst"
	"gopkg.in/yaml.v3"
)

// secretsFolder is where a container puts its secrets.
const secretsFolder = "/run/secrets"

// Confinement decides which files a value written through the API may name. A
// session may send messages anywhere, but may not make the program read or
// write a file outside the config folder.
type Confinement struct {
	// Dir is the config folder.
	Dir string
	// Held is the values the running file has already, which are left alone.
	Held map[string]bool
	// Written is the files the running config already has the program write, in
	// a setting of the written kind: such a file is no news to it. They are as
	// placesOf gives them.
	Written map[string]bool
	// Confirmed says the sender proved who they are for this request, so that a
	// written-kind path setting may name a file that exists.
	Confirmed bool
	// own is the program's own files, which no path may name; worked out from Dir
	// when it is nil.
	own *ownFiles
}

// ownFiles is the program's own files for the folder.
func (c Confinement) ownFiles() ownFiles {
	if c.own != nil {
		return *c.own
	}
	return ownFilesOf(c.Dir)
}

// OutsideError is a value that names a file outside the folder it may be in.
// It says which setting, and never what the operating system said.
type OutsideError struct {
	Index int
	Path  []any
	// Own says the value names one of the program's own files, not a file outside
	// the folder.
	Own bool
}

func (e *OutsideError) Error() string {
	if e.Own {
		return OwnFileMessage
	}
	return fmt.Sprintf("%s must name a file inside the config folder", pathText(e.Path))
}

// ExistsError is a value of a setting the program writes to that names a file
// that exists already, which the request did not prove it may write to.
type ExistsError struct {
	Index int
	Path  []any
}

// ExistsMessage is what a person is told of such a value.
const ExistsMessage = "That file exists already. Enter your password to write to it, or choose a new name."

func (e *ExistsError) Error() string { return ExistsMessage }

// pathText writes a config path as Steps[1].Send.Webhook.URL.
func pathText(path []any) string {
	var b strings.Builder
	for i, part := range path {
		if n, ok := part.(int); ok {
			fmt.Fprintf(&b, "[%d]", n)
			continue
		}
		if i > 0 {
			b.WriteByte('.')
		}
		fmt.Fprint(&b, part)
	}
	return b.String()
}

// plainLocalPath tells whether p can name a file on one of this machine's own
// disks: it names no share, device or other volume. Such a name is refused on
// every system and before any call that touches the file system, because opening
// a share makes Windows sign in to the server it names.
func plainLocalPath(p string) bool {
	sep := func(c byte) bool { return c == '/' || c == '\\' }
	switch {
	case p == "" || strings.ContainsRune(p, 0):
		return false
	case len(p) >= 2 && sep(p[0]) && (sep(p[1]) || p[1] == '?' || p[1] == '.'):
		// \\server\share, //server/share, \\?\, \\.\ and \??\.
		return false
	case len(p) >= 2 && p[1] == ':':
		// A drive is a place on Windows only, and only with a path after it.
		if runtime.GOOS != "windows" || !unicode.IsLetter(rune(p[0])) || len(p) < 3 || !sep(p[2]) {
			return false
		}
		p = p[2:]
	}
	// A colon anywhere else names a stream or a device on Windows.
	return runtime.GOOS != "windows" || !strings.Contains(p, ":")
}

// absolute is where p is, relative to dir. ok is false for a path that cannot be
// inside a folder here.
func absolute(dir, p string) (string, bool) {
	switch {
	case p == "" || strings.ContainsRune(p, 0):
		return "", false
	case filepath.IsAbs(p):
	case p[0] == '/' || p[0] == '\\':
		// Rooted on the current drive: not under the folder.
	default:
		p = filepath.Join(dir, p)
	}
	abs, err := filepath.Abs(p)
	return abs, err == nil
}

// resolved is p with every symbolic link in it followed, as far as it exists. What
// does not exist yet is added back as written, so a file that is about to be
// made is placed by where its folder really is.
//
// ok is false for a link that leads to a share or a device.
func resolved(p string) (path string, ok bool) {
	var rest []string
	for hops := 0; ; {
		if real, err := evalSymlinks(p); err == nil {
			for i := len(rest) - 1; i >= 0; i-- {
				real = filepath.Join(real, rest[i])
			}
			return real, true
		}
		if info, err := os.Lstat(p); err == nil && info.Mode()&fs.ModeSymlink != 0 && hops < 40 {
			// A link that leads nowhere yet: the file is made where it points.
			to, err := os.Readlink(p)
			if err != nil || !plainLocalPath(to) {
				return "", false
			}
			if !filepath.IsAbs(to) {
				to = filepath.Join(filepath.Dir(p), to)
			}
			p, hops = to, hops+1
			continue
		}
		parent := filepath.Dir(p)
		if parent == p {
			return p, true
		}
		rest = append(rest, filepath.Base(p))
		p = parent
	}
}

// evalSymlinks is what follows links; a test replaces it to see that a name that
// is refused never reaches it.
var evalSymlinks = filepath.EvalSymlinks

func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// inside tells whether the file p names is in one of the folders.
func (c Confinement) inside(p string, folders ...string) bool {
	if !plainLocalPath(p) {
		return false
	}
	abs, ok := absolute(c.Dir, p)
	if !ok {
		return false
	}
	target, ok := resolved(abs)
	if !ok {
		return false
	}
	for _, folder := range folders {
		root, ok := absolute(c.Dir, folder)
		if !ok {
			continue
		}
		if real, ok := resolved(root); ok && within(real, target) {
			return true
		}
	}
	return false
}

// settingOf names the setting a config path leads to, whatever list item it is
// in and in whatever case it is written: Steps[].Send.JSONLines.Path.
func settingOf(path []any) string {
	var b strings.Builder
	for _, part := range path {
		if _, ok := part.(int); ok {
			b.WriteString("[]")
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(strings.ToLower(fmt.Sprint(part)))
	}
	return b.String()
}

// heldKey is how Held names a value of a setting: the running file may repeat
// the value it has where it has it, and nowhere else.
func heldKey(path []any, value string) string { return settingOf(path) + "=" + value }

// expanded is what the loader reads value as: with the environment variables in
// it worked out, as the whole file is before it is read. ok is false for a
// reference that cannot be worked out.
func expanded(value string) (text string, ok bool) {
	if !strings.Contains(value, "$") {
		return value, true
	}
	text, err := envsubst.EvalEnv(value)
	return text, err == nil
}

// What is wrong with a value a request writes.
type valueProblem int

const (
	valueFine valueProblem = iota
	// valueOutside names a file where it may not be.
	valueOutside
	// valueOwn names one of the program's own files.
	valueOwn
	// valueExists names a file that exists, where the program writes.
	valueExists
)

// checkValue says whether a value the API writes at path, into a place of this
// kind, may stand. A file: secret is in the config folder or in /run/secrets and
// is none of the program's own files; a path setting is in the config folder and
// names none of the program's own files, whatever the running file holds; and
// one the program writes to names no file that exists, unless the running file
// writes there already or the sender proved who they are. A reference is judged
// by what it stands for, as the loader would read it.
func (c Confinement) checkValue(value string, pl place, at []any) valueProblem {
	text, ok := expanded(value)
	file, isFile := strings.CutPrefix(text, secretFilePrefix)
	secret, path := pl.secret, pl.path
	switch {
	case ok && path && text != "" && c.ownFiles().names(c.Dir, uriFile(text)):
		return valueOwn
	case ok && secret && isFile && file != "" && c.ownFiles().names(c.Dir, file):
		return valueOwn
	}
	if c.Held[heldKey(at, value)] {
		return valueFine
	}
	var inside bool
	switch {
	case secret && !ok:
		// A reference that cannot be worked out is read as a file or not at all.
		inside = !strings.HasPrefix(value, secretFilePrefix)
	case secret && isFile:
		inside = file == "" || c.inside(file, c.Dir, secretsFolder)
	case path && !ok:
		inside = value == ""
	case path:
		// A "file:" value is a URI that SQLite opens from the working folder; no
		// path setting is written so through the API.
		inside = text == "" || !strings.HasPrefix(text, "file:") && c.inside(text, c.Dir)
	default:
		inside = true
	}
	switch {
	case !inside:
		return valueOutside
	case ok && pl.writes && text != "" && !c.Confirmed && c.existing(text):
		return valueExists
	}
	return valueFine
}

// existing tells whether the file a written-kind value names is there, in any of
// the places the program looks for it, and the running config does not already
// have the program write to it.
func (c Confinement) existing(p string) bool {
	if !plainLocalPath(p) {
		return false
	}
	found := false
	for _, place := range placesOf(c.Dir, p) {
		if c.Written[foldCase(place)] {
			return false
		}
		if _, err := os.Stat(place); err == nil {
			found = true
		}
	}
	return found
}

// place is what the config says of one spot in it.
type place struct {
	t      reflect.Type
	where  string
	secret bool
	path   bool
	// writes says the program writes to the file the setting names.
	writes bool
	// known is false for a key no setting has.
	known bool
}

// placeOf is the place a config path leads to, from the Config.
func placeOf(path []any) (place, error) {
	return placeIn(reflect.TypeFor[Config](), "", path)
}

// placeIn is placeOf from a value of type t.
func placeIn(t reflect.Type, where string, path []any) (pl place, err error) {
	pl = place{t: t, where: where, known: true}
	for i, part := range path {
		for pl.t.Kind() == reflect.Pointer {
			pl.t = pl.t.Elem()
		}
		switch key := part.(type) {
		case string:
			switch pl.t.Kind() {
			case reflect.Struct:
				m, ok := find(members(pl.t, typeKey(pl.t, pl.where)), key)
				if !ok {
					return place{}, fmt.Errorf("there is no setting named %q at %s", key, pathText(path[:i]))
				}
				pl = place{t: m.Field.Type, where: m.child(), secret: m.secret(), path: m.Field.Tag.Get("path") == "true", writes: m.Field.Tag.Get("writes") == "true", known: true}
			case reflect.Map:
				pl.t = pl.t.Elem()
			default:
				return place{}, fmt.Errorf("%s has no setting named %q", pathText(path[:i]), key)
			}
		case int:
			if pl.t.Kind() != reflect.Slice && pl.t.Kind() != reflect.Array {
				return place{}, fmt.Errorf("%s is not a list", pathText(path[:i]))
			}
			pl.t = pl.t.Elem()
		default:
			return place{}, fmt.Errorf("a config path holds names and numbers, not %T", part)
		}
	}
	for pl.t.Kind() == reflect.Pointer {
		pl.t = pl.t.Elem()
	}
	return pl, nil
}

// walkPlaces calls visit for every scalar under n, which is at pos and has the
// place pl, and for the kept markers. A key no setting has is visited with
// known false.
func walkPlaces(n *yaml.Node, pl place, pos []any, visit func(n *yaml.Node, pl place, pos []any) error) error {
	for pl.t != nil && pl.t.Kind() == reflect.Pointer {
		pl.t = pl.t.Elem()
	}
	switch n.Kind {
	case yaml.DocumentNode:
		for _, child := range n.Content {
			if err := walkPlaces(child, pl, pos, visit); err != nil {
				return err
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, value := n.Content[i].Value, n.Content[i+1]
			next, err := placeIn(orAny(pl.t), pl.where, []any{key})
			if pl.t == nil || err != nil {
				next = place{}
			} else if pl.t.Kind() == reflect.Map {
				// Map values inherit what the map is.
				next.secret, next.path, next.writes = pl.secret, pl.path, pl.writes
			}
			if err := walkPlaces(value, next, append(slicesClip(pos), key), visit); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for i, child := range n.Content {
			next := place{}
			if pl.t != nil && (pl.t.Kind() == reflect.Slice || pl.t.Kind() == reflect.Array) {
				next = place{t: pl.t.Elem(), where: pl.where, secret: pl.secret, path: pl.path, writes: pl.writes, known: true}
			}
			if err := walkPlaces(child, next, append(slicesClip(pos), i), visit); err != nil {
				return err
			}
		}
	case yaml.ScalarNode:
		return visit(n, pl, pos)
	}
	return nil
}

func orAny(t reflect.Type) reflect.Type {
	if t == nil {
		return reflect.TypeFor[any]()
	}
	return t
}

func slicesClip(pos []any) []any { return pos[:len(pos):len(pos)] }

// checkNode is what a value that is about to be written must satisfy: a kept
// marker only where there is a secret, and a file or path inside its folder.
func (c Confinement) checkNode(n *yaml.Node, pl place, pos []any, index int) error {
	return walkPlaces(n, pl, pos, func(s *yaml.Node, at place, where []any) error {
		switch {
		case s.Tag == keptTag:
			if !at.secret {
				return &OpError{Index: index, Message: fmt.Sprintf("%s is not a secret, so there is nothing to keep", pathText(where))}
			}
		case s.ShortTag() == "!!str" && at.known:
			switch problem := c.checkValue(s.Value, at, where); problem {
			case valueFine:
			case valueExists:
				return &ExistsError{Index: index, Path: where}
			default:
				return &OutsideError{Index: index, Path: where, Own: problem == valueOwn}
			}
		}
		return nil
	})
}

// readsDifferently tells whether the loader reads data as another tree than the
// one in which each value is expanded on its own. The loader expands the whole
// text at once, and a ${NAME:- that one value opens runs on to the next } of any
// later value or comment, so the values that were confined are not the ones read.
// A text that cannot be expanded or read is not read at all, and so is not a
// difference; one that expands to text that cannot be read as YAML is.
func readsDifferently(data []byte) bool {
	text := string(data)
	if !strings.Contains(text, "$") {
		return false
	}
	whole, err := envsubst.EvalEnv(text)
	if err != nil {
		return false
	}
	var own, loaded yaml.Node
	if yaml.Unmarshal(data, &own) != nil {
		return false
	}
	return yaml.Unmarshal([]byte(whole), &loaded) != nil || !sameWhenExpanded(&own, &loaded)
}

// sameWhenExpanded tells whether loaded is own with every name and value
// expanded on its own.
func sameWhenExpanded(own, loaded *yaml.Node) bool {
	if own.Kind != loaded.Kind || len(own.Content) != len(loaded.Content) {
		return false
	}
	if own.Kind == yaml.ScalarNode || own.Kind == yaml.AliasNode {
		if got, _ := expanded(own.Value); got != loaded.Value {
			return false
		}
	}
	if got, _ := expanded(own.Anchor); got != loaded.Anchor {
		return false
	}
	for i := range own.Content {
		if !sameWhenExpanded(own.Content[i], loaded.Content[i]) {
			return false
		}
	}
	return true
}
