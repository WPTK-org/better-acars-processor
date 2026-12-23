package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// The most an edit may take.
const (
	// MaxOps is the most ops one request may hold.
	MaxOps = 100
	// MaxStepYAML is the most text setStepYAML takes.
	MaxStepYAML = 64 << 10
	// MaxDraft is the largest draft.
	MaxDraft = 1 << 20
)

// Op is one edit of the draft. The names are part of the HTTP API.
type Op struct {
	Op    string `json:"op"`
	Path  []any  `json:"path,omitempty"`
	Value any    `json:"value,omitempty"`
	Index *int   `json:"index,omitempty"`
	From  *int   `json:"from,omitempty"`
	To    *int   `json:"to,omitempty"`
	// Step is the step insertStep adds.
	Step map[string]any `json:"step,omitempty"`
	// ID is the step revertStep puts back.
	ID   string `json:"id,omitempty"`
	YAML string `json:"yaml,omitempty"`
}

// OpError is an op that cannot be done.
type OpError struct {
	Index   int
	Message string
}

func (e *OpError) Error() string { return fmt.Sprintf("op %d: %s", e.Index, e.Message) }

// YAMLError is step YAML that cannot be used.
type YAMLError struct {
	Index, Line int
	Message     string
}

func (e *YAMLError) Error() string {
	return fmt.Sprintf("op %d: line %d: %s", e.Index, e.Line, e.Message)
}

// LimitError is an edit that is too large.
type LimitError struct{ Message string }

func (e *LimitError) Error() string { return e.Message }

// Edit is the result of ops.
type Edit struct {
	// Data is the new text of the draft.
	Data []byte
	// Table is the draft's steps.
	Table *StepTable
	// SameAsRunning says the draft means what the running config does, so it is not kept.
	SameAsRunning bool
}

// editor applies ops to the node tree of a draft.
type editor struct {
	doc    *yaml.Node
	run    *yaml.Node // the running config, aliases and merges worked out; nil if empty
	runDoc *yaml.Node
	table  *StepTable
	conf   Confinement
	index  int
	// budget is what copying nodes may still use.
	budget int
}

// ApplyOps does ops on the draft, or on the running config when there is no
// draft, and gives the new text. Either all of them are done or an error says
// which one failed and nothing is changed. table is the draft's steps (nil when
// there is no draft). dir is the config folder, which values are confined to.
func ApplyOps(running, draft []byte, table *StepTable, ops []Op, dir string) (*Edit, error) {
	if len(ops) > MaxOps {
		return nil, &OpError{Index: MaxOps, Message: fmt.Sprintf("at most %d ops in a request", MaxOps)}
	}
	base := running
	if draft != nil {
		base = draft
	}
	e := &editor{budget: treeBudget, conf: Confinement{Dir: dir, Held: heldValues(running)}}
	var err error
	if e.doc, err = parseForEdit(base); err != nil {
		return nil, &OpError{Message: err.Error()}
	}
	runDoc, err := parseForEdit(running)
	if err != nil {
		return nil, &OpError{Message: "the running config cannot be read: " + err.Error()}
	}
	e.runDoc = runDoc
	e.run = expandedRoot(running)
	runSteps := stepsOf(runDoc.Content[0])
	steps := stepsOf(e.doc.Content[0])
	switch {
	case draft == nil:
		table = NewStepTable(len(runSteps))
	case table == nil || len(table.Steps) != len(steps):
		table = RebuildStepTable(runSteps, steps)
	}
	e.table = table.Clone()
	for i, op := range ops {
		e.index = i
		if err := e.apply(op); err != nil {
			return nil, err
		}
	}
	if err := e.fixAliasOrder(); err != nil {
		return nil, err
	}
	data, err := marshalDoc(e.doc, bytes.Contains(base, []byte("\r\n")))
	if err != nil {
		return nil, &OpError{Index: len(ops), Message: "the draft cannot be written"}
	}
	if len(data) > MaxDraft {
		return nil, &LimitError{Message: "the draft would be larger than 1 MiB"}
	}
	return &Edit{Data: data, Table: e.table, SameAsRunning: Equivalent(running, data)}, nil
}

// heldValues are the values of the running config that a write is checked
// against: a value the file already has is left alone.
func heldValues(running []byte) map[string]bool {
	held := map[string]bool{}
	var collect func(n *yaml.Node)
	collect = func(n *yaml.Node) {
		if n == nil {
			return
		}
		if n.Kind == yaml.ScalarNode {
			held[n.Value] = true
		}
		for _, child := range n.Content {
			collect(child)
		}
	}
	collect(expandedRoot(running))
	return held
}

// parseForEdit reads data as a document with a mapping at its root. Nothing is
// an empty mapping.
func parseForEdit(data []byte) (*yaml.Node, error) {
	document, extra, err := parseDocument(data)
	if err != nil {
		return nil, fmt.Errorf("it is not YAML: %s", yamlProblem(err))
	}
	if extra != nil {
		return nil, errors.New("it has a second YAML document")
	}
	doc := &document
	if doc.Kind != yaml.DocumentNode {
		doc = &yaml.Node{Kind: yaml.DocumentNode}
	}
	if len(doc.Content) == 0 {
		doc.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
	}
	root := doc.Content[0]
	switch {
	case root.Kind == yaml.ScalarNode && root.ShortTag() == "!!null":
		doc.Content[0] = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", HeadComment: root.HeadComment, LineComment: root.LineComment, FootComment: root.FootComment}
	case root.Kind == yaml.AliasNode:
		return nil, errors.New("it is only an alias")
	case root.Kind != yaml.MappingNode:
		return nil, errors.New("it is not a mapping")
	}
	return doc, nil
}

var lineInError = regexp.MustCompile(`line (\d+)`)

// yamlProblem is what the YAML library said, without its prefix.
func yamlProblem(err error) string {
	text := strings.TrimPrefix(strings.TrimSpace(err.Error()), "yaml: ")
	return lineInProblem.ReplaceAllString(text, "")
}

// lineInProblem is the "line 3: " the library puts first; the error has the line on its own.
var lineInProblem = regexp.MustCompile(`^line \d+: `)

func errorLine(err error) int {
	if m := lineInError.FindStringSubmatch(err.Error()); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// marshalDoc writes the tree with two spaces of indent, and the line ends the
// file had.
//
// shortcut: the encoder keeps comments but not blank lines, and writes block
// lists with the dash indented; upgrade if a layout-preserving YAML library is
// ever wanted.
func marshalDoc(doc *yaml.Node, crlf bool) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if crlf {
		out = bytes.ReplaceAll(out, []byte("\n"), []byte("\r\n"))
	}
	return out, nil
}

// Equivalent tells whether two config texts mean the same: comments, layout
// and the order of keys do not count.
func Equivalent(a, b []byte) bool {
	var x, y any
	if yaml.Unmarshal(a, &x) != nil || yaml.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	return reflect.DeepEqual(x, y)
}

// StepNodes are the steps of the config in data, as written. A file that does
// not parse has none.
func StepNodes(data []byte) []*yaml.Node {
	doc, err := parseForEdit(data)
	if err != nil {
		return nil
	}
	return stepsOf(doc.Content[0])
}

func stepsOf(root *yaml.Node) []*yaml.Node {
	if steps := child(root, "Steps"); steps != nil && steps.Kind == yaml.SequenceNode {
		return steps.Content
	}
	return nil
}

func opErr(index int, format string, args ...any) *OpError {
	return &OpError{Index: index, Message: fmt.Sprintf(format, args...)}
}

func (e *editor) fail(format string, args ...any) error { return opErr(e.index, format, args...) }

func (e *editor) apply(op Op) error {
	need := func(name string, v *int) (int, error) {
		if v == nil {
			return 0, e.fail("%s needs %q", op.Op, name)
		}
		return *v, nil
	}
	switch op.Op {
	case "set":
		return e.set(op)
	case "unset":
		return e.unset(op)
	case "revert":
		return e.revert(op)
	case "insertItem":
		i, err := need("index", op.Index)
		if err != nil {
			return err
		}
		return e.insertItem(op, i)
	case "deleteItem":
		i, err := need("index", op.Index)
		if err != nil {
			return err
		}
		return e.deleteItem(op, i)
	case "moveItem":
		from, err := need("from", op.From)
		if err != nil {
			return err
		}
		to, err := need("to", op.To)
		if err != nil {
			return err
		}
		return e.moveItem(op, from, to)
	case "insertStep":
		i, err := need("index", op.Index)
		if err != nil {
			return err
		}
		return e.insertStep(i, op.Step)
	case "moveStep":
		from, err := need("from", op.From)
		if err != nil {
			return err
		}
		to, err := need("to", op.To)
		if err != nil {
			return err
		}
		return e.moveStep(from, to)
	case "deleteStep":
		i, err := need("index", op.Index)
		if err != nil {
			return err
		}
		return e.deleteStep(i)
	case "revertStep":
		return e.revertStep(op.ID)
	case "setStepYAML":
		i, err := need("index", op.Index)
		if err != nil {
			return err
		}
		return e.setStepYAML(i, op.YAML)
	}
	return e.fail("%q is not an op", op.Op)
}

// normPath makes the numbers of a path that came from JSON into ints.
func normPath(path []any) ([]any, error) {
	out := make([]any, len(path))
	for i, part := range path {
		switch v := part.(type) {
		case string:
			out[i] = v
		case int:
			out[i] = v
		case float64:
			if v != float64(int(v)) {
				return nil, errors.New("a position in a path is a whole number")
			}
			out[i] = int(v)
		case json.Number:
			n, err := v.Int64()
			if err != nil {
				return nil, errors.New("a position in a path is a whole number")
			}
			out[i] = int(n)
		default:
			return nil, errors.New("a path holds names and numbers")
		}
		if n, ok := out[i].(int); ok && n < 0 {
			return nil, errors.New("a position in a path is not negative")
		}
	}
	return out, nil
}

// isSteps tells whether a path part names the Steps list.
func isSteps(part any) bool {
	name, ok := part.(string)
	return ok && strings.EqualFold(name, "Steps")
}

// pathOf is the checked path of an op.
func (e *editor) pathOf(op Op, min int) ([]any, error) {
	path, err := normPath(op.Path)
	if err != nil {
		return nil, e.fail("%s", err)
	}
	if len(path) < min {
		return nil, e.fail("%s needs a path", op.Op)
	}
	return path, nil
}

// copyNode is a copy of n with every alias in it worked out and no anchors.
func (e *editor) copyNode(n *yaml.Node) (*yaml.Node, error) {
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if e.budget--; e.budget < 0 {
		return nil, e.fail("the config expands to too many values")
	}
	c := *n
	c.Anchor = ""
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, child := range n.Content {
		var err error
		if c.Content[i], err = e.copyNode(child); err != nil {
			return nil, err
		}
	}
	return &c, nil
}

// freeAnchor makes every alias of n a copy, so that a change to n is not seen
// through them.
func (e *editor) freeAnchor(n *yaml.Node) error {
	var err error
	var walk func(m *yaml.Node)
	walk = func(m *yaml.Node) {
		for i, child := range m.Content {
			switch {
			case err != nil:
				return
			case child.Kind == yaml.AliasNode && child.Alias == n:
				m.Content[i], err = e.copyNode(n)
			default:
				walk(child)
			}
		}
	}
	walk(e.doc)
	n.Anchor = ""
	return err
}

// inlineMerge writes what a mapping merges as keys of its own, so that one of
// them can be changed on its own.
func (e *editor) inlineMerge(m *yaml.Node) error {
	var pairs []*yaml.Node
	own := map[string]bool{}
	var merges []*yaml.Node
	for i := 0; i+1 < len(m.Content); i += 2 {
		if isMerge(m.Content[i]) {
			merges = append(merges, m.Content[i+1])
			continue
		}
		own[m.Content[i].Value] = true
		pairs = append(pairs, m.Content[i], m.Content[i+1])
	}
	for _, source := range merges {
		list := []*yaml.Node{source}
		if source.Kind == yaml.SequenceNode {
			list = source.Content
		}
		for _, from := range list {
			from, err := e.copyNode(from)
			if err != nil {
				return err
			}
			for i := 0; i+1 < len(from.Content); i += 2 {
				if key := from.Content[i].Value; !own[key] {
					own[key] = true
					pairs = append(pairs, from.Content[i], from.Content[i+1])
				}
			}
		}
	}
	m.Content = pairs
	return nil
}

func hasMerge(m *yaml.Node) bool {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if isMerge(m.Content[i]) {
			return true
		}
	}
	return false
}

// pairIndex is where the key is in a mapping, as written or in another case.
func pairIndex(m *yaml.Node, key string) int {
	found := -1
	for i := 0; i+1 < len(m.Content); i += 2 {
		switch name := m.Content[i].Value; {
		case name == key && !isMerge(m.Content[i]):
			return i
		case found < 0 && strings.EqualFold(name, key) && !isMerge(m.Content[i]):
			found = i
		}
	}
	return found
}

// slot is the place the node at path is held, so that it can be replaced: a
// pointer into the Content of its parent. create makes what is missing; without
// it a path that leads nowhere gives nil. An alias on the way is made a copy
// and a mapping that merges is written out, so that what is changed is this
// spot only. A secret in a node on the way is untouched.
func (e *editor) slot(path []any, create bool) (**yaml.Node, error) {
	node := e.doc.Content[0]
	var at **yaml.Node = &e.doc.Content[0]
	for i, part := range path {
		if node.Kind == yaml.AliasNode {
			c, err := e.copyNode(node)
			if err != nil {
				return nil, err
			}
			*at, node = c, c
		}
		if node.Anchor != "" {
			if err := e.freeAnchor(node); err != nil {
				return nil, err
			}
		}
		if node.Kind == yaml.ScalarNode && node.ShortTag() == "!!null" && create {
			// Nothing there yet: it becomes what the path needs.
			if _, isKey := part.(string); isKey {
				node.Kind, node.Tag, node.Value, node.Style = yaml.MappingNode, "!!map", "", 0
			} else {
				node.Kind, node.Tag, node.Value, node.Style = yaml.SequenceNode, "!!seq", "", 0
			}
		}
		switch key := part.(type) {
		case string:
			if node.Kind != yaml.MappingNode {
				return nil, e.fail("%s is not a mapping", pathText(path[:i]))
			}
			k := pairIndex(node, key)
			if k < 0 && hasMerge(node) {
				if err := e.inlineMerge(node); err != nil {
					return nil, err
				}
				k = pairIndex(node, key)
			}
			if k < 0 {
				if !create {
					return nil, nil
				}
				node.Content = append(node.Content,
					&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
					&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"})
				k = len(node.Content) - 2
			}
			at = &node.Content[k+1]
		case int:
			if node.Kind != yaml.SequenceNode {
				return nil, e.fail("%s is not a list", pathText(path[:i]))
			}
			if key >= len(node.Content) {
				if !create {
					return nil, nil
				}
				return nil, e.fail("%s has %d items, so there is no item %d", pathText(path[:i]), len(node.Content), key)
			}
			at = &node.Content[key]
		}
		node = *at
	}
	if node.Anchor != "" {
		// What the caller changes here must not change what is an alias of it.
		if err := e.freeAnchor(node); err != nil {
			return nil, err
		}
	}
	return at, nil
}

// jsonNode makes the YAML node of a JSON value. {"$secret":"set"} is the
// kept marker.
func jsonNode(v any) (*yaml.Node, error) {
	switch v := v.(type) {
	case map[string]any:
		if len(v) == 1 && v["$secret"] == "set" {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: keptTag}, nil
		}
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			value, err := jsonNode(v[k])
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, value)
		}
		return n, nil
	case []any:
		n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, item := range v {
			value, err := jsonNode(item)
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, value)
		}
		return n, nil
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return jsonNode(i)
		}
		f, err := v.Float64()
		if err != nil {
			return nil, errors.New("a number is not a number")
		}
		return jsonNode(f)
	case nil, bool, string, int, int64, float64:
		var n yaml.Node
		if err := n.Encode(v); err != nil {
			return nil, err
		}
		return &n, nil
	}
	return nil, fmt.Errorf("a value of type %T is not JSON", v)
}

// checkWrite checks a value an op is about to write at path, and makes the
// secrets it keeps. old is what is there now.
func (e *editor) checkWrite(val *yaml.Node, path []any, old *yaml.Node) error {
	pl, err := placeOf(path)
	if err != nil {
		return e.fail("%s", err)
	}
	if pl.secret && val.Kind == yaml.ScalarNode && val.Tag != keptTag && val.ShortTag() != "!!str" && val.ShortTag() != "!!null" {
		return e.fail("%s is a secret and takes text", pathText(path))
	}
	return e.checkNode(val, pl, path, old)
}

func (e *editor) checkNode(val *yaml.Node, pl place, path []any, old *yaml.Node) error {
	if err := e.conf.checkNode(val, pl, path, e.index); err != nil {
		return err
	}
	return e.restoreKept(val, old, path)
}

// restoreKept puts the secret that is in old in place of every kept marker in n.
func (e *editor) restoreKept(n, old *yaml.Node, path []any) error {
	for old != nil && old.Kind == yaml.AliasNode {
		old = old.Alias
	}
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Tag != keptTag {
			return nil
		}
		if old == nil || old.Kind != yaml.ScalarNode || old.Tag == keptTag {
			return e.fail("%s has no secret to keep", pathText(path))
		}
		comments := *n
		*n = *old
		n.Anchor = ""
		n.HeadComment, n.LineComment, n.FootComment = comments.HeadComment, comments.LineComment, comments.FootComment
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			if err := e.restoreKept(n.Content[i+1], child(old, n.Content[i].Value), append(slicesClip(path), n.Content[i].Value)); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for i, item := range n.Content {
			var was *yaml.Node
			if old != nil && old.Kind == yaml.SequenceNode && i < len(old.Content) {
				was = old.Content[i]
			}
			if err := e.restoreKept(item, was, append(slicesClip(path), i)); err != nil {
				return err
			}
		}
	}
	return nil
}

// put makes val the node in the slot. A scalar over a scalar is changed where
// it stands, so that its comments stay.
func put(at **yaml.Node, val *yaml.Node) {
	old := *at
	if old == nil {
		*at = val
		return
	}
	if old.Kind == yaml.ScalarNode && val.Kind == yaml.ScalarNode {
		old.Tag, old.Value, old.Style = val.Tag, val.Value, val.Style
		return
	}
	if val.HeadComment == "" {
		val.HeadComment = old.HeadComment
	}
	if val.LineComment == "" {
		val.LineComment = old.LineComment
	}
	if val.FootComment == "" {
		val.FootComment = old.FootComment
	}
	*at = val
}

// stepsPath tells whether the path leads to the list of steps or one of its steps.
func stepsPath(path []any) bool { return len(path) > 0 && isSteps(path[0]) && len(path) <= 2 }

func (e *editor) set(op Op) error {
	path, err := e.pathOf(op, 1)
	if err != nil {
		return err
	}
	if stepsPath(path) {
		return e.fail("a step is changed with the step ops, not set")
	}
	val, err := jsonNode(op.Value)
	if err != nil {
		return e.fail("%s", err)
	}
	at, err := e.slot(path, true)
	if err != nil {
		return err
	}
	if err := e.checkWrite(val, path, *at); err != nil {
		return err
	}
	put(at, val)
	return nil
}

func (e *editor) unset(op Op) error {
	path, err := e.pathOf(op, 1)
	if err != nil {
		return err
	}
	if stepsPath(path) {
		return e.fail("a step is removed with deleteStep, not unset")
	}
	last, ok := path[len(path)-1].(string)
	if !ok {
		return e.fail("an item of a list is removed with deleteItem, not unset")
	}
	if _, err := placeOf(path); err != nil {
		return e.fail("%s", err)
	}
	parent, err := e.slot(path[:len(path)-1], false)
	if err != nil || parent == nil {
		return err
	}
	m := *parent
	if m.Kind != yaml.MappingNode {
		return nil
	}
	if k := pairIndex(m, last); k < 0 && hasMerge(m) {
		if err := e.inlineMerge(m); err != nil {
			return err
		}
	}
	if k := pairIndex(m, last); k >= 0 {
		m.Content = slices.Delete(m.Content, k, k+2)
	}
	return nil
}

// runningNode is the node of the running config that a draft path stands for,
// nil when the running config has none. Steps are found by their identity.
func (e *editor) runningNode(path []any) (*yaml.Node, error) {
	if len(path) >= 2 && isSteps(path[0]) {
		i, ok := path[1].(int)
		if !ok || i >= len(e.table.Steps) {
			return nil, e.fail("there is no step %v", path[1])
		}
		k, ok := runningIndex(e.table.Steps[i].RunningID)
		if !ok {
			return nil, e.fail("step %d was added in the draft: take it out with revertStep", i)
		}
		path = append([]any{path[0], k}, path[2:]...)
	}
	n := e.run
	for _, part := range path {
		if n == nil {
			return nil, nil
		}
		switch key := part.(type) {
		case string:
			n = child(n, key)
		case int:
			if n.Kind != yaml.SequenceNode || key >= len(n.Content) {
				return nil, nil
			}
			n = n.Content[key]
		}
	}
	return n, nil
}

func (e *editor) revert(op Op) error {
	path, err := e.pathOf(op, 1)
	if err != nil {
		return err
	}
	if len(path) == 1 && isSteps(path[0]) {
		return e.fail("steps are put back with revertStep")
	}
	if len(path) == 2 && isSteps(path[0]) {
		return e.fail("a step is put back with revertStep")
	}
	want, err := e.runningNode(path)
	if err != nil {
		return err
	}
	if want == nil {
		return e.unset(Op{Op: "unset", Path: path})
	}
	val, err := e.copyNode(want)
	if err != nil {
		return err
	}
	at, err := e.slot(path, true)
	if err != nil {
		return err
	}
	put(at, val)
	return nil
}

// list is the sequence at path, made if it is missing.
func (e *editor) list(path []any) (*yaml.Node, error) {
	if _, err := placeOf(path); err != nil {
		return nil, e.fail("%s", err)
	}
	at, err := e.slot(path, true)
	if err != nil {
		return nil, err
	}
	if (*at).Kind == yaml.AliasNode {
		c, err := e.copyNode(*at)
		if err != nil {
			return nil, err
		}
		*at = c
	}
	n := *at
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null" {
		n.Kind, n.Tag, n.Value, n.Style = yaml.SequenceNode, "!!seq", "", 0
	}
	if n.Kind != yaml.SequenceNode {
		return nil, e.fail("%s is not a list", pathText(path))
	}
	return n, nil
}

func (e *editor) insertItem(op Op, index int) error {
	path, err := e.pathOf(op, 1)
	if err != nil {
		return err
	}
	if len(path) == 1 && isSteps(path[0]) {
		step, _ := op.Value.(map[string]any)
		return e.insertStep(index, step)
	}
	list, err := e.list(path)
	if err != nil {
		return err
	}
	if index < 0 || index > len(list.Content) {
		return e.fail("%s has %d items, so there is no place %d", pathText(path), len(list.Content), index)
	}
	val, err := jsonNode(op.Value)
	if err != nil {
		return e.fail("%s", err)
	}
	if err := e.checkWrite(val, append(slicesClip(path), index), nil); err != nil {
		return err
	}
	list.Content = slices.Insert(list.Content, index, val)
	return nil
}

func (e *editor) deleteItem(op Op, index int) error {
	path, err := e.pathOf(op, 1)
	if err != nil {
		return err
	}
	if len(path) == 1 && isSteps(path[0]) {
		return e.deleteStep(index)
	}
	list, err := e.list(path)
	if err != nil {
		return err
	}
	if index < 0 || index >= len(list.Content) {
		return e.fail("%s has %d items, so there is no item %d", pathText(path), len(list.Content), index)
	}
	list.Content = slices.Delete(list.Content, index, index+1)
	return nil
}

func (e *editor) moveItem(op Op, from, to int) error {
	path, err := e.pathOf(op, 1)
	if err != nil {
		return err
	}
	if len(path) == 1 && isSteps(path[0]) {
		return e.moveStep(from, to)
	}
	list, err := e.list(path)
	if err != nil {
		return err
	}
	n := len(list.Content)
	if from < 0 || from >= n || to < 0 || to >= n {
		return e.fail("%s has %d items, so %d to %d is not a move", pathText(path), n, from, to)
	}
	item := list.Content[from]
	list.Content = slices.Insert(slices.Delete(list.Content, from, from+1), to, item)
	return nil
}

// stepList is the draft's Steps, kept in line with the table.
func (e *editor) stepList() (*yaml.Node, error) { return e.list([]any{"Steps"}) }

func (e *editor) insertStep(index int, step map[string]any) error {
	if step == nil {
		return e.fail("insertStep needs a step")
	}
	val, err := jsonNode(step)
	if err != nil {
		return e.fail("%s", err)
	}
	return e.insertStepNode(index, val)
}

func (e *editor) insertStepNode(index int, val *yaml.Node) error {
	list, err := e.stepList()
	if err != nil {
		return err
	}
	if index < 0 || index > len(list.Content) {
		return e.fail("there are %d steps, so there is no place %d", len(list.Content), index)
	}
	if val.Kind != yaml.MappingNode {
		return e.fail("a step is a mapping")
	}
	if err := e.checkWrite(val, []any{"Steps", index}, nil); err != nil {
		return err
	}
	list.Content = slices.Insert(list.Content, index, val)
	e.table.insert(index)
	return nil
}

func (e *editor) moveStep(from, to int) error {
	list, err := e.stepList()
	if err != nil {
		return err
	}
	n := len(list.Content)
	if from < 0 || from >= n || to < 0 || to >= n {
		return e.fail("there are %d steps, so %d to %d is not a move", n, from, to)
	}
	step := list.Content[from]
	list.Content = slices.Insert(slices.Delete(list.Content, from, from+1), to, step)
	e.table.move(from, to)
	return nil
}

func (e *editor) deleteStep(index int) error {
	list, err := e.stepList()
	if err != nil {
		return err
	}
	if index < 0 || index >= len(list.Content) {
		return e.fail("there are %d steps, so there is no step %d", len(list.Content), index)
	}
	list.Content = slices.Delete(list.Content, index, index+1)
	e.table.remove(index)
	return nil
}

func (e *editor) revertStep(id string) error {
	list, err := e.stepList()
	if err != nil {
		return err
	}
	at := e.table.indexOf(id)
	if strings.HasPrefix(id, "n") {
		if at < 0 {
			return e.fail("there is no step %s", id)
		}
		list.Content = slices.Delete(list.Content, at, at+1)
		e.table.Steps = slices.Delete(e.table.Steps, at, at+1)
		return nil
	}
	k, ok := runningIndex(id)
	runSteps := stepsOf(e.runDoc.Content[0])
	if !ok || k >= len(runSteps) {
		return e.fail("there is no running step %s", id)
	}
	was, err := e.copyNode(runSteps[k])
	if err != nil {
		return err
	}
	// It goes after the nearest running step before it that the draft has.
	to := 0
	for j := k - 1; j >= 0 && to == 0; j-- {
		if i := e.table.indexOf(runningStepID(j)); i >= 0 {
			to = i + 1
		}
	}
	if at < 0 {
		// Deleted: it comes back.
		e.table.Deleted = slices.DeleteFunc(e.table.Deleted, func(d string) bool { return d == id })
		list.Content = slices.Insert(list.Content, to, was)
		e.table.Steps = slices.Insert(e.table.Steps, to, StepEntry{ID: id, RunningID: id})
		return nil
	}
	entry := e.table.Steps[at]
	entry.Moved = false
	// A step that is where it belongs keeps its place; one that was moved goes back.
	if !e.table.movedSet()[at] {
		to = at
	}
	list.Content = slices.Delete(list.Content, at, at+1)
	e.table.Steps = slices.Delete(e.table.Steps, at, at+1)
	if at < to && to != at {
		to--
	}
	list.Content = slices.Insert(list.Content, to, was)
	e.table.Steps = slices.Insert(e.table.Steps, to, entry)
	return nil
}

func (e *editor) setStepYAML(index int, text string) error {
	if len(text) > MaxStepYAML {
		return &LimitError{Message: "a step's YAML is at most 64 KiB"}
	}
	list, err := e.stepList()
	if err != nil {
		return err
	}
	if index < 0 || index >= len(list.Content) {
		return e.fail("there are %d steps, so there is no step %d", len(list.Content), index)
	}
	var doc yaml.Node
	dec := yaml.NewDecoder(strings.NewReader(text))
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return &YAMLError{Index: e.index, Line: errorLine(err), Message: yamlProblem(err)}
	}
	var step *yaml.Node
	switch {
	case len(doc.Content) == 0:
		step = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	default:
		step = doc.Content[0]
		step.HeadComment = doc.HeadComment + step.HeadComment
	}
	if err := refuseAnchors(step, e.index); err != nil {
		return err
	}
	if step.Kind != yaml.MappingNode {
		return &YAMLError{Index: e.index, Line: step.Line, Message: "a step is a mapping"}
	}
	var next yaml.Node
	if err := dec.Decode(&next); !errors.Is(err, io.EOF) {
		return &YAMLError{Index: e.index, Line: next.Line, Message: "a step is one YAML document"}
	}
	at := &list.Content[index]
	if (*at).Anchor != "" {
		if err := e.freeAnchor(*at); err != nil {
			return err
		}
	}
	old := *at
	for old.Kind == yaml.AliasNode {
		old = old.Alias
	}
	path := []any{"Steps", index}
	if err := e.checkNode(step, place{t: reflect.TypeFor[ProcessingStep](), known: true}, path, old); err != nil {
		return err
	}
	step.Anchor = ""
	put(at, step)
	return nil
}

// refuseAnchors says what is wrong with an anchor or an alias in client YAML,
// which has nothing to refer to.
func refuseAnchors(n *yaml.Node, index int) error {
	switch {
	case n.Kind == yaml.AliasNode:
		return &YAMLError{Index: index, Line: n.Line, Message: "an alias is not accepted: write the value out"}
	case n.Anchor != "":
		return &YAMLError{Index: index, Line: n.Line, Message: "an anchor is not accepted"}
	}
	for _, c := range n.Content {
		if err := refuseAnchors(c, index); err != nil {
			return err
		}
	}
	return nil
}

// fixAliasOrder writes out an alias whose anchor is not before it in the text,
// which a delete or a move can cause, and which the decoder would refuse.
func (e *editor) fixAliasOrder() error {
	seen := map[*yaml.Node]bool{}
	var err error
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		for i, c := range n.Content {
			if err != nil {
				return
			}
			if c.Kind == yaml.AliasNode {
				if !seen[c.Alias] {
					n.Content[i], err = e.copyNode(c)
				}
				continue
			}
			if c.Anchor != "" {
				seen[c] = true
			}
			walk(c)
		}
	}
	walk(e.doc)
	return err
}
