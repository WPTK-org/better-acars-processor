package config

import (
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strings"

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
var userinfo = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/\s@?#]*@`)

// maskUserinfo hides the name and password in every address in text.
func maskUserinfo(text string) string {
	if !strings.Contains(text, "@") {
		return text
	}
	return userinfo.ReplaceAllString(text, "${1}***@")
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
	// Document is the YAML as written, with comments, a secret as !kept.
	Document string
	// Steps is the YAML of each step, worked out the same way.
	Steps []string
	// Effective is every setting with its default, zeros included, or nil
	// when the config does not load.
	Effective any
}

// treeBudget is the most nodes a config may expand to, as for the key check.
const treeBudget = 100_000

// expandedRoot is the tree of data with aliases and merges worked out, which is
// what the decoder reads. nil when data is not YAML or expands to too much.
func expandedRoot(data []byte) *yaml.Node {
	document, _, err := parseDocument(data)
	if err != nil || len(document.Content) == 0 {
		return nil
	}
	budget := treeBudget
	root := expandAliases(document.Content[0], &budget)
	if root == nil {
		return nil
	}
	(&keyCheck{misplaced: map[*yaml.Node]misplacedKey{}}).resolve(root)
	return root
}

// View builds what a page is shown of the config in data. Nothing in it holds a
// secret, the text of a reference or the content of a file. A file the config
// names is never opened here. dir is where its files are.
func View(data []byte, dir string) (view FileView) {
	view.File, view.Steps = map[string]any{}, []string{}
	document, _, err := parseDocument(data)
	root := expandedRoot(data)
	if err != nil || root == nil {
		return view
	}
	maskTree(root, reflect.TypeFor[Config](), "", false)
	view.File = jsonOf(root)
	for _, step := range stepNodes(root) {
		// A step that cannot be written still has its place, so ids stay in line.
		text, _ := yaml.Marshal(step)
		view.Steps = append(view.Steps, string(text))
	}
	// The document keeps its comments and aliases, and says what it hides
	// where the secret was written.
	maskTree(&document, reflect.TypeFor[Config](), "", false)
	plainMergeKeys(&document)
	if text, err := yaml.Marshal(&document); err == nil {
		view.Document = string(text)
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

// effectiveView loads data as the program does, files of secrets included, and
// returns every setting it has. nil when the config does not load. A value the
// file writes as a reference stays that text: what a variable or file held is
// never part of the answer.
func effectiveView(data []byte, dir string) any {
	loaded, _, err := Parse(data, dir, Options{})
	if err != nil {
		return nil
	}
	return effectiveOf(reflect.ValueOf(loaded.Config), expandedRoot(data), "", false)
}

// effectiveOf is the JSON value of v, with every field, zeros included, so that
// a setting that is 0 differs from one that is not set (a null). source is what
// the file wrote there, or nil. A literal secret is hidden. Where the file
// wrote a reference, the reference is what is shown.
//
// shortcut: a value that an environment variable brings in as YAML structure
// has no node in source and is shown as it loaded; upgrade if a variable that
// holds more than one value is ever supported.
func effectiveOf(v reflect.Value, source *yaml.Node, where string, secret bool) any {
	if source != nil && source.Kind == yaml.ScalarNode && keepsText(source.Value) {
		return maskUserinfo(source.Value)
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return effectiveOf(v.Elem(), source, where, secret)
	case reflect.Struct:
		out := map[string]any{}
		for _, m := range members(v.Type(), typeKey(v.Type(), where)) {
			field, err := v.FieldByIndexErr(m.Index)
			if err != nil {
				continue
			}
			out[m.Name] = effectiveOf(field, child(source, m.Name), m.child(), m.secret())
		}
		return out
	case reflect.Slice, reflect.Array:
		out := make([]any, v.Len())
		for i := range out {
			var itemSource *yaml.Node
			if source != nil && source.Kind == yaml.SequenceNode && i < len(source.Content) {
				itemSource = source.Content[i]
			}
			out[i] = effectiveOf(v.Index(i), itemSource, where, secret)
		}
		return out
	case reflect.Map:
		out := map[string]any{}
		for _, key := range v.MapKeys() {
			name := fmt.Sprint(key.Interface())
			out[name] = effectiveOf(v.MapIndex(key), child(source, name), where, secret)
		}
		return out
	case reflect.String:
		text := v.String()
		switch {
		case text == "":
			return ""
		case secret:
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

// Defaults are what an unset setting is: the program settings after
// ApplyDefaults, and each module of a step as it is before any of its
// settings are given.
func Defaults() (settings any, modules map[string]any) {
	var c Config
	ApplyDefaults(&c)
	// Whether the output is a terminal is about where the program runs.
	c.ACARSProcessorSettings.ColorOutput = nil
	settings = effectiveOf(reflect.ValueOf(c.ACARSProcessorSettings), nil, "", false)
	modules = map[string]any{}
	var step ProcessingStep
	add := func(part string, m core.Module) {
		key := part + "." + m.Info().Block
		if m.Info().Block == part {
			key = part
		}
		modules[key] = effectiveOf(reflect.ValueOf(m).Elem(), nil, "", false)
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

// plainMergeKeys makes the encoder write a merge key as <<, not with its tag.
func plainMergeKeys(n *yaml.Node) {
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if isMerge(n.Content[i]) {
				n.Content[i].Tag = ""
			}
		}
	}
	for _, child := range n.Content {
		plainMergeKeys(child)
	}
}
