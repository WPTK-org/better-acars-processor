package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"gopkg.in/yaml.v3"
)

// What the views show in place of a literal secret. In YAML it is the tag
// !kept, which no real string can equal.
const keptTag = "!kept"

var secretSet = map[string]any{"$secret": "set"}

// member is one key a struct type takes in the file.
type member struct {
	// Name is the key.
	Name  string
	Field reflect.StructField
	// Index leads to the field from the type members was called on, through
	// embedded structs.
	Index []int
	// Where names the type that declares the field, for nonSecret. A type
	// with no name of its own is named by where it is.
	Where string
}

// typeKey is how nonSecret names t, which sits under where when it has no name.
func typeKey(t reflect.Type, where string) string {
	if t.Name() != "" {
		return t.String()
	}
	return where
}

// members lists the keys of t as the decoder reads them, those of embedded
// structs included. where is typeKey(t, ...).
func members(t reflect.Type, where string) (out []member) {
	for i := range t.NumField() {
		field := t.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		switch {
		case name == "-" || !field.IsExported():
		case field.Anonymous && name == "" && field.Type.Kind() == reflect.Struct:
			for _, inner := range members(field.Type, typeKey(field.Type, where+"."+field.Name)) {
				inner.Index = append([]int{i}, inner.Index...)
				out = append(out, inner)
			}
		default:
			if name == "" {
				name = field.Name
			}
			out = append(out, member{name, field, []int{i}, where})
		}
	}
	return out
}

// find is the member the decoder reads key into: the exact name, else the one
// that differs only in case.
func find(ms []member, key string) (member, bool) {
	for _, m := range ms {
		if m.Name == key {
			return m, true
		}
	}
	for _, m := range ms {
		if strings.EqualFold(m.Name, key) {
			return m, true
		}
	}
	return member{}, false
}

// item is the type of what a field holds one or many of.
func item(t reflect.Type) reflect.Type {
	for {
		switch t.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			t = t.Elem()
		default:
			return t
		}
	}
}

// Text tells whether the field holds text, or a list or map of it.
func (m member) text() bool { return item(m.Field.Type).Kind() == reflect.String }

// key is how nonSecret names the field.
func (m member) key() string { return m.Where + "." + m.Field.Name }

// child is where the types under the field are: it names the ones with no name.
func (m member) child() string { return m.key() }

// secret tells whether the views hide the field. A text field that is neither
// tagged nor decided is hidden, so a field nobody decided fails closed.
func (m member) secret() bool {
	switch {
	case m.Field.Tag.Get("secret") == "true":
		return true
	case !m.text(), m.Field.Tag.Get("path") == "true":
		return false
	}
	return !nonSecret[m.key()]
}

// decided tells whether the field has been chosen as secret, a path or neither.
func (m member) decided() bool {
	return m.Field.Tag.Get("secret") == "true" || m.Field.Tag.Get("path") == "true" || nonSecret[m.key()]
}

// walkMembers calls visit for every setting of every struct type under t, once
// for each type.
func walkMembers(t reflect.Type, where string, visit func(member)) {
	seen := map[string]bool{}
	var walk func(t reflect.Type, where string)
	walk = func(t reflect.Type, where string) {
		t = item(t)
		if t.Kind() != reflect.Struct {
			return
		}
		where = typeKey(t, where)
		if seen[where] {
			return
		}
		seen[where] = true
		for _, m := range members(t, where) {
			visit(m)
			walk(m.Field.Type, m.child())
		}
	}
	walk(t, where)
}

// An address with a name and a password in it.
// It runs to the last @ before the authority ends, as a password may hold one.
var userinfo = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/\s?#]*@`)

// maskUserinfo hides the name and password in every address in text.
func maskUserinfo(text string) string {
	if !strings.Contains(text, "@") {
		return text
	}
	return userinfo.ReplaceAllString(text, "${1}***@")
}

// secretNames matches the name of a setting that is secret in some place,
// then a colon, then its value: a quoted text, or what is left up to a closing
// brace or the end of the line. A value ends where it is not known to, so what
// follows it in a flow mapping is lost with it.
var secretNames = sync.OnceValue(func() *regexp.Regexp {
	names := map[string]bool{}
	walkMembers(reflect.TypeFor[Config](), "", func(m member) {
		if m.secret() {
			names[regexp.QuoteMeta(m.Name)] = true
		}
	})
	list := make([]string, 0, len(names))
	for name := range names {
		list = append(list, name)
	}
	slices.Sort(list)
	return regexp.MustCompile(`(?im)(^|[^a-z0-9_])((?:` + strings.Join(list, "|") + `)["']?[ \t]*:[ \t]*)("(?:[^"\\\n]|\\.)*"|'[^'\n]*'|[^}\n]*)`)
})

// maskComment hides what a comment says of a secret: the value after the name
// of a secret setting, which a commented-out line can still hold, and the name
// and password in an address.
func maskComment(text string) string {
	if text == "" {
		return text
	}
	lines := strings.Split(text, "\n")
	// The indent of the line that names a secret, while the lines under it,
	// indented more, may hold its value: a block scalar or a nested value.
	under := -1
	for i, line := range lines {
		indent := commentIndent(line)
		if under >= 0 && indent > under && strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#")) != "" {
			lines[i] = "#" + keptTag
			continue
		}
		under = -1
		if masked := secretNames().ReplaceAllString(line, "${1}${2}"+keptTag); masked != line {
			under = indent
			line = masked
		}
		lines[i] = maskUserinfo(line)
	}
	return strings.Join(lines, "\n")
}

// commentIndent is how far a comment line's text is indented after its #.
func commentIndent(line string) int {
	rest := strings.TrimLeft(line, " \t")
	rest = strings.TrimPrefix(rest, "#")
	return len(rest) - len(strings.TrimLeft(rest, " \t"))
}

// maskComments does so for the comments of n and every node under it.
func maskComments(n *yaml.Node) {
	n.HeadComment, n.LineComment, n.FootComment = maskComment(n.HeadComment), maskComment(n.LineComment), maskComment(n.FootComment)
	for _, child := range n.Content {
		maskComments(child)
	}
}

// isReference tells whether text names an environment variable. A reference is
// shown as written and never expanded.
func isReference(text string) bool { return strings.Contains(text, "${") }

// keepsText tells whether a value is shown as written: a reference or the name
// of a file.
func keepsText(text string) bool {
	return isReference(text) || strings.HasPrefix(text, secretFilePrefix)
}

// plainTags are the tags of scalars with no local meaning.
var plainTags = map[string]bool{"!!str": true, "!!int": true, "!!float": true, "!!bool": true, "!!null": true, "!!timestamp": true}

// maskTree hides every secret under n, which is a value of type t (nil when
// nothing is known of it). Whatever is not known is hidden: a key no setting
// has can be a secret that is misspelt. A value that is an alias is hidden where
// it is written.
func maskTree(n *yaml.Node, t reflect.Type, where string, secret bool) {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch n.Kind {
	case yaml.DocumentNode:
		for _, child := range n.Content {
			maskTree(child, t, where, secret)
		}
	case yaml.MappingNode:
		switch {
		case t != nil && t.Kind() == reflect.Struct:
			ms := members(t, typeKey(t, where))
			for i := 0; i+1 < len(n.Content); i += 2 {
				if m, ok := find(ms, n.Content[i].Value); ok {
					maskTree(n.Content[i+1], m.Field.Type, m.child(), m.secret())
				} else {
					maskTree(n.Content[i+1], nil, "", true)
				}
			}
		case t != nil && t.Kind() == reflect.Map:
			for i := 1; i < len(n.Content); i += 2 {
				maskTree(n.Content[i], t.Elem(), where, secret)
			}
		default:
			for i := 1; i < len(n.Content); i += 2 {
				maskTree(n.Content[i], nil, "", true)
			}
		}
	case yaml.SequenceNode:
		for _, child := range n.Content {
			if t != nil && (t.Kind() == reflect.Slice || t.Kind() == reflect.Array) {
				maskTree(child, t.Elem(), where, secret)
			} else {
				maskTree(child, nil, "", true)
			}
		}
	case yaml.ScalarNode:
		maskScalar(n, t, secret)
	}
}

func maskScalar(n *yaml.Node, t reflect.Type, secret bool) {
	tag := n.ShortTag()
	switch {
	case tag == "!!null", keptTagged(n):
	case keepsText(n.Value):
		n.Value = maskUserinfo(n.Value)
	case secret && n.Value == "" && tag == "!!str":
	case !secret && t != nil && plainTags[tag] && plainKind(t, tag):
		if t.Kind() == reflect.String {
			n.Value = maskUserinfo(n.Value)
		}
	default:
		*n = yaml.Node{Kind: yaml.ScalarNode, Tag: keptTag, Anchor: n.Anchor, HeadComment: n.HeadComment, LineComment: n.LineComment, FootComment: n.FootComment, Line: n.Line, Column: n.Column}
	}
}

func keptTagged(n *yaml.Node) bool { return n.Tag == keptTag }

// plainKind tells whether a scalar with this tag can be what a setting of type
// t holds, which holds nothing secret unless it is text.
func plainKind(t reflect.Type, tag string) bool {
	switch t.Kind() {
	case reflect.String:
		return true
	case reflect.Bool:
		return tag == "!!bool"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return tag == "!!int"
	case reflect.Float32, reflect.Float64:
		return tag == "!!int" || tag == "!!float"
	}
	return false
}

// jsonOf is the JSON value of a tree that maskTree has been through and that has
// no aliases or merges left.
func jsonOf(n *yaml.Node) any {
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil
		}
		return jsonOf(n.Content[0])
	case yaml.MappingNode:
		out := map[string]any{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			out[n.Content[i].Value] = jsonOf(n.Content[i+1])
		}
		return out
	case yaml.SequenceNode:
		out := make([]any, len(n.Content))
		for i, child := range n.Content {
			out[i] = jsonOf(child)
		}
		return out
	case yaml.ScalarNode:
		var value any
		switch {
		case keptTagged(n):
			return secretSet
		case n.ShortTag() == "!!null":
			return nil
		case n.ShortTag() == "!!str":
			return n.Value
		case n.Decode(&value) != nil:
			return n.Value
		}
		return value
	}
	return nil
}

// FileView is what the file says, shown to a page, with its secrets hidden.
type FileView struct {
	// File is the settings as written, with aliases and merges worked out.
	File any
	// Steps is the YAML of each step, with aliases and merges worked out, a
	// secret as !kept and the comments kept, what they say of a secret hidden.
	Steps []string
	// Effective is every setting with its default, zeros included, or nil
	// when the file cannot be decoded into the config or expands past the node
	// budget.
	Effective any
}

// treeBudget is the most nodes a config may expand to, as for the key check.
const treeBudget = 100_000

// expandedRoot is the tree of data with aliases and merges worked out, which is
// what the decoder reads, with its comments when comments says so. nil when
// data is not YAML or has no content or expands to too much.
func expandedRoot(data []byte, comments bool) *yaml.Node {
	document, _, err := parseDocument(data)
	if err != nil || len(document.Content) == 0 {
		return nil
	}
	budget := treeBudget
	root := expandAliases(document.Content[0], &budget, comments)
	if root == nil {
		return nil
	}
	(&keyCheck{misplaced: map[*yaml.Node]misplacedKey{}}).resolve(root)
	return root
}

// View builds what a page is shown of the config in data. Nothing in it holds a
// secret, the text of a reference or the content of a file. No secret file is read.
func View(data []byte, dir string) (view FileView) {
	view.File, view.Steps = map[string]any{}, []string{}
	if _, _, err := parseDocument(data); err != nil {
		return view
	}
	root := expandedRoot(data, true)
	if root == nil {
		// A config with nothing in it loads, and has every setting at its default;
		// one that expands to too much has no effective view.
		view.Effective = effectiveView(data, dir)
		return view
	}
	maskTree(root, reflect.TypeFor[Config](), "", false)
	maskComments(root)
	view.File = jsonOf(root)
	for _, step := range stepNodes(root) {
		// A step that cannot be written still has its place, so ids stay in line.
		text, _ := yaml.Marshal(step)
		view.Steps = append(view.Steps, string(text))
	}
	view.Effective = effectiveView(data, dir)
	return view
}
// stepNodes are the steps of a tree.
func stepNodes(root *yaml.Node) []*yaml.Node {
	if root.Kind != yaml.MappingNode {
		return nil
	}
	if steps := child(root, "Steps"); steps != nil && steps.Kind == yaml.SequenceNode {
		return steps.Content
	}
	return nil
}

// child is the value of key in a mapping, written in the case of a setting or
// not.
func child(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	var found *yaml.Node
	for i := 0; i+1 < len(n.Content); i += 2 {
		switch name := n.Content[i].Value; {
		case name == key:
			return n.Content[i+1]
		case strings.EqualFold(name, key) && found == nil:
			found = n.Content[i+1]
		}
	}
	return found
}

// viewParse is the one reading the effective view is built from: the config as
// the program loads it, with no secret file opened.
func viewParse(data []byte, dir string) (Loaded, []string, error) {
	return Parse(data, dir, Options{Sandbox: true})
}

// effectiveView loads data as the program does, and returns every setting it
// has. It reads no secret file: a value written as file:PATH stays that text,
// and what a variable or file held is never part of the answer. Whether the
// config is valid is for the checks and the run state to say, so the settings
// are shown as far as the reading got when an option is wrong. nil only when
// the file cannot be decoded into the config (not a mapping, say) or expands
// past the node budget.
func effectiveView(data []byte, dir string) any {
	loaded, _, err := viewParse(data, dir)
	var undecoded undecodedError
	var wrongType *json.UnmarshalTypeError
	if errors.As(err, &undecoded) || errors.As(err, &wrongType) && wrongType.Type == reflect.TypeFor[Config]() {
		return nil
	}
	root := expandedRoot(data, false)
	if root == nil {
		// Nothing in the file to tell a value from what a variable brought in.
		if document, _, err := parseDocument(data); err != nil || len(document.Content) != 0 {
			return nil
		}
	}
	// A default that ApplyDefaults sets only because another setting is set (a
	// digest's time, a feed's port) is told by running it again on a copy in
	// which no text the file does not name exists, so that nothing a variable
	// brought in can be an input. Once per view.
	defaults := loaded.Config
	clearUnnamed(reflect.ValueOf(&defaults).Elem(), root, "")
	ApplyDefaults(&defaults)
	return effectiveOf(reflect.ValueOf(loaded.Config), reflect.ValueOf(defaults), root, "", false, false, isReference(string(data)))
}

// clearUnnamed makes v a deep copy in which every text the file (source) does
// not name is "". v is a settable value that shares its pointers, slices and
// maps with the config it was copied from, which is left as it was.
func clearUnnamed(v reflect.Value, source *yaml.Node, where string) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			copied := reflect.New(v.Type().Elem())
			copied.Elem().Set(v.Elem())
			v.Set(copied)
			clearUnnamed(copied.Elem(), source, where)
		}
	case reflect.Interface:
		if !v.IsNil() && v.Elem().Kind() == reflect.Pointer {
			copied := reflect.New(v.Elem().Type()).Elem()
			copied.Set(v.Elem())
			clearUnnamed(copied, source, where)
			v.Set(copied)
		}
	case reflect.Struct:
		for _, m := range members(v.Type(), typeKey(v.Type(), where)) {
			if field, err := v.FieldByIndexErr(m.Index); err == nil {
				clearUnnamed(field, child(source, m.Name), m.child())
			}
		}
	case reflect.Slice:
		if v.IsNil() {
			return
		}
		copied := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		reflect.Copy(copied, v)
		v.Set(copied)
		// As in effectiveOf: when a reference changed the length, no item is the file's.
		aligned := source != nil && source.Kind == yaml.SequenceNode && len(source.Content) == v.Len()
		for i := range v.Len() {
			var itemSource *yaml.Node
			if aligned {
				itemSource = source.Content[i]
			}
			clearUnnamed(v.Index(i), itemSource, where)
		}
	case reflect.Map:
		if v.IsNil() {
			return
		}
		copied := reflect.MakeMapWithSize(v.Type(), v.Len())
		for _, key := range v.MapKeys() {
			entry := reflect.New(v.Type().Elem()).Elem()
			entry.Set(v.MapIndex(key))
			clearUnnamed(entry, child(source, fmt.Sprint(key.Interface())), where)
			copied.SetMapIndex(key, entry)
		}
		v.Set(copied)
	case reflect.String:
		if source == nil {
			v.SetString("")
		}
	}
}

// effectiveOf is the JSON value of v, with every field, zeros included, so that
// a setting that is 0 differs from one that is not set (a null). source is what
// the file wrote there, or nil. A literal secret is hidden. Where the file
// wrote a reference, the reference is what is shown. hidden is set where a
// value came from a variable that the file's text cannot be matched to, such as
// the entries a variable adds to a mapping: every text under it is hidden,
// since it may be a secret. expands is set when the file has a reference
// anywhere, since the text of a variable is spliced in before the file is read
// and may add keys, as a value or a merge: then every text the file does not
// name is hidden, unless it is the compile-time default of that setting, which
// def holds (invalid where there is none): that reveals nothing from the
// environment.
func effectiveOf(v, def reflect.Value, source *yaml.Node, where string, secret, hidden, expands bool) any {
	if source != nil && source.Kind == yaml.ScalarNode && keepsText(source.Value) {
		return maskUserinfo(source.Value)
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return effectiveOf(v.Elem(), unwrap(def), source, where, secret, hidden, expands)
	case reflect.Struct:
		out := map[string]any{}
		for _, m := range members(v.Type(), typeKey(v.Type(), where)) {
			field, err := v.FieldByIndexErr(m.Index)
			if err != nil {
				continue
			}
			named := child(source, m.Name)
			var defField reflect.Value
			if def = unwrap(def); def.IsValid() && def.Kind() == reflect.Struct {
				defField, _ = def.FieldByIndexErr(m.Index)
			}
			out[m.Name] = effectiveOf(field, defField, named, m.child(), m.secret(), hidden || (named == nil && expands), expands)
		}
		return out
	case reflect.Slice, reflect.Array:
		out := make([]any, v.Len())
		// A reference that holds several values makes the list longer than the
		// file's, and then no item can be told from what the file wrote.
		moved := source != nil && source.Kind == yaml.SequenceNode && len(source.Content) != v.Len()
		for i := range out {
			var itemSource *yaml.Node
			if source != nil && source.Kind == yaml.SequenceNode && i < len(source.Content) {
				itemSource = source.Content[i]
			}
			var defItem reflect.Value
			if def = unwrap(def); def.IsValid() && (def.Kind() == reflect.Slice || def.Kind() == reflect.Array) && i < def.Len() {
				defItem = def.Index(i)
			}
			out[i] = effectiveOf(v.Index(i), defItem, itemSource, where, secret, hidden || moved, expands)
		}
		return out
	case reflect.Map:
		out := map[string]any{}
		for _, key := range v.MapKeys() {
			name := fmt.Sprint(key.Interface())
			named := child(source, name)
			out[name] = effectiveOf(v.MapIndex(key), reflect.Value{}, named, where, secret, hidden || (named == nil && expands), expands)
		}
		return out
	case reflect.String:
		text := v.String()
		switch {
		case text == "":
			return ""
		case !secret && hidden && unwrap(def).IsValid() && unwrap(def).Kind() == reflect.String && unwrap(def).String() == text:
			return maskUserinfo(text)
		case secret || hidden:
			return secretSet
		}
		return maskUserinfo(text)
	case reflect.Bool:
		return v.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return v.Uint()
	case reflect.Float32, reflect.Float64:
		if f := v.Float(); !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
		return nil
	}
	// Anything else is not a setting a person wrote.
	if v.IsZero() {
		return nil
	}
	return secretSet
}

// unwrap follows pointers and interfaces to the value; invalid where nil.
func unwrap(v reflect.Value) reflect.Value {
	for v.IsValid() && (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) {
		v = v.Elem()
	}
	return v
}

// Defaults are what an unset setting is: the program settings after
// ApplyDefaults, and each module of a step as it is before any of its
// settings are given.
func Defaults() (settings any, modules map[string]any) {
	var c Config
	ApplyDefaults(&c)
	// Whether the output is a terminal is about where the program runs.
	c.ACARSProcessorSettings.ColorOutput = nil
	settings = effectiveOf(reflect.ValueOf(c.ACARSProcessorSettings), reflect.Value{}, nil, "", false, false, false)
	modules = map[string]any{}
	var step ProcessingStep
	add := func(part string, m core.Module) {
		key := part + "." + m.Info().Block
		if m.Info().Block == part {
			key = part
		}
		modules[key] = effectiveOf(reflect.ValueOf(m).Elem(), reflect.Value{}, nil, "", false, false, false)
	}
	for _, m := range step.Filter.Modules() {
		add("Filter", m)
	}
	for _, m := range step.Annotate.Modules() {
		add("Annotate", m)
	}
	add("Redact", &step.Redact)
	for _, m := range step.Send.Modules() {
		add("Send", m)
	}
	return settings, modules
}
