package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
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
	// The most levels, text and $$ in a value a request writes, see refuseLarge. A
	// draft holds as many $$, or as many as the running config.
	maxDepth   = 60
	maxText    = 64 << 10
	maxEscapes = 1000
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
	doc *yaml.Node
	// text is what doc was read from, was a copy of doc as it was read, and orig which
	// node of the copy is which of doc.
	text   string
	was    *yaml.Node
	orig   map[*yaml.Node]*yaml.Node
	run    *yaml.Node // the running config, aliases and merges worked out; nil if empty
	runDoc *yaml.Node
	// steps is where the draft had its steps.
	steps *writtenSteps
	table *StepTable
	conf  Confinement
	index int
	// budget is what copying nodes may still use.
	budget int
	// fresh is the scalars a client wrote in this request, as against those the
	// file had; kept is the secrets restored from the file for a marker.
	fresh map[*yaml.Node]bool
	kept  map[*yaml.Node]bool
	// homes is where each secret there was before the request, and each copy of one,
	// was sent: the objects of the draft and of the running config that held it.
	homes map[*yaml.Node][]*sentObject
	// before are the objects that have a destination, as the draft and the running
	// config had them; away is where a secret was first in an object that sends
	// elsewhere than its homes.
	before [2]map[string]*sentObject
	away   map[*yaml.Node]int
	// rewritten is the nodes a request sent the content of.
	rewritten map[*yaml.Node]*rewrite
	stepEdits
	// guard is the references there were before the request.
	guard *refGuard
	// confirmed says the sender proved who they are for this request: references
	// may be written and are not asked for again with a changed destination.
	confirmed bool
}

// ApplyOps does ops on the draft, or on the running config when there is no
// draft, and gives the new text. Either all of them are done or an error says
// which one failed and nothing is changed. table is the draft's steps, or those
// of the last draft when there is none now (nil when there never was one). dir is
// the config folder, which values are confined to.
func ApplyOps(running, draft []byte, table *StepTable, ops []Op, dir string) (*Edit, error) {
	return ApplyOpsConfirmed(running, draft, table, ops, dir, false)
}

// ApplyOpsConfirmed is ApplyOps for a request whose sender has proved who they
// are for this one request, as the caller has checked (confirmed). Such a request
// may write a reference (a value read from the environment or a file, and a
// value of a setting that names a file whose content is sent), and may keep the
// references of an object whose destination it changes. Nothing else is let
// through: a literal secret is still entered again when its destination changes,
// and the confinement of every value and the program's own files hold as ever.
func ApplyOpsConfirmed(running, draft []byte, table *StepTable, ops []Op, dir string, confirmed bool) (*Edit, error) {
	if len(ops) > MaxOps {
		return nil, &OpError{Index: MaxOps, Message: fmt.Sprintf("at most %d ops in a request", MaxOps)}
	}
	base := running
	if draft != nil {
		base = draft
	}
	// The text is worked on with plain line ends, and written with the file's own.
	crlf := bytes.Contains(base, []byte("\r\n"))
	e := &editor{text: string(bytes.ReplaceAll(base, []byte("\r\n"), []byte("\n"))), confirmed: confirmed, budget: treeBudget, fresh: map[*yaml.Node]bool{}, kept: map[*yaml.Node]bool{}, homes: map[*yaml.Node][]*sentObject{}, away: map[*yaml.Node]int{}, rewritten: map[*yaml.Node]*rewrite{}, stepEdits: stepEdits{back: map[*yaml.Node]*putBack{}, lifted: map[*yaml.Node]bool{}}}
	own := ownFilesOf(dir)
	e.conf = Confinement{Dir: dir, Held: heldValues(running), own: &own}
	var err error
	if e.doc, err = parseForEdit([]byte(e.text)); err != nil {
		return nil, &OpError{Message: err.Error()}
	}
	runText := string(bytes.ReplaceAll(running, []byte("\r\n"), []byte("\n")))
	runDoc, err := parseForEdit([]byte(runText))
	if err != nil {
		return nil, &OpError{Message: "the running config cannot be read: " + err.Error()}
	}
	e.runDoc = runDoc
	e.run = expandedRoot(running, false)
	runSteps := stepsOf(runDoc.Content[0])
	steps := stepsOf(e.doc.Content[0])
	switch {
	case draft == nil:
		table = NewStepTable(len(runSteps), table)
	case table == nil || len(table.Steps) != len(steps):
		table = RebuildStepTable(runSteps, steps, nil, table, false)
	}
	e.table = table.Clone()
	e.orig = map[*yaml.Node]*yaml.Node{}
	e.was = pristine(e.doc, e.orig)
	e.steps, e.running = stepsIn(e.text, e.was, nil), stepsIn(runText, runDoc, e.rewritten)
	runIDs := tableIDs(NewStepTable(len(runSteps), nil))
	e.before = [2]map[string]*sentObject{sendObjects(e.doc, tableIDs(table)), sendObjects(runDoc, runIDs)}
	e.learnHomes(e.before[0], e.before[0])
	e.learnHomes(e.before[1], e.before[1])
	// An object of the draft can be sent back to where the running config has it.
	e.learnHomes(e.before[0], e.before[1])
	if e.run != nil {
		run := sendObjects(e.run, runIDs)
		e.learnHomes(run, run)
	}
	e.startGuard(tableIDs(table), runIDs)
	for i, op := range ops {
		e.index = i
		if err := e.apply(op); err != nil {
			return nil, err
		}
		if err := e.checkReferences(); err != nil {
			return nil, err
		}
		e.noteDestinations()
	}
	if err := e.fixAliasOrder(); err != nil {
		return nil, err
	}
	if err := e.checkDestinations(); err != nil {
		return nil, err
	}
	data, err := e.write(crlf)
	if err != nil {
		return nil, &OpError{Index: len(ops), Message: "the draft cannot be written"}
	}
	if len(data) > MaxDraft {
		return nil, &LimitError{Message: "the draft would be larger than 1 MiB"}
	}
	if most := max(maxEscapes, bytes.Count(running, []byte("$$"))); bytes.Count(data, []byte("$$")) > most {
		return nil, &LimitError{Message: fmt.Sprintf("the draft may hold $$ at most %d times", most)}
	}
	if err := checkWrites(running, draft, data, dir, ops, own, confirmed); err != nil {
		return nil, err
	}
	// shortcut: a running file that already reads differently turns this check off,
	// since its own text cannot be told from what the request wrote.
	if readsDifferently(data) && !readsDifferently(running) {
		return nil, &OpError{Index: max(len(ops)-1, 0), Message: "a ${ that is not closed in the same value runs on into other text, so the file would be read as something else: close each reference in the value that opens it"}
	}
	return &Edit{Data: data, Table: e.table, SameAsRunning: Equivalent(running, data)}, nil
}

// write is the text of the edited tree: the text it was read from, changed where
// the edit is. When that text cannot be followed, or is not read as the tree, the
// tree is written out whole. An edit that neither way is read as is refused.
func (e *editor) write(crlf bool) ([]byte, error) {
	steps := stepsOf(e.doc.Content[0])
	e.whole = e.whole && slices.EqualFunc(e.table.Steps, NewStepTable(len(stepsOf(e.runDoc.Content[0])), nil).Steps, func(a, b StepEntry) bool { return a.RunningID == b.RunningID })
	for i, step := range steps {
		if b := e.back[step]; b != nil {
			b.prev, b.next = -1, len(b.in.at.lines)
			if i > 0 {
				b.prev, _ = runningIndex(e.table.Steps[i-1].RunningID)
			}
			if i+1 < len(steps) {
				if k, ok := runningIndex(e.table.Steps[i+1].RunningID); ok && k > b.index {
					b.next = k
				}
			}
		}
	}
	spliced, ok := splice(e.text, e.was, e.doc, e.orig, e.rewritten, e.stepEdits)
	out := []byte(spliced)
	if !ok || !readsAs(out, e.doc) {
		var err error
		if out, err = marshalDoc(e.doc, false); err != nil {
			return nil, err
		}
		if !readsAs(out, e.doc) {
			return nil, errors.New("the text would not be read as the edit")
		}
	}
	if crlf {
		out = bytes.ReplaceAll(out, []byte("\n"), []byte("\r\n"))
	}
	return out, nil
}

// tableIDs are the ids of the steps of a table, in order.
func tableIDs(t *StepTable) []string {
	ids := make([]string, len(t.Steps))
	for i, s := range t.Steps {
		ids[i] = s.ID
	}
	return ids
}

// learnHomes notes that the secrets of objects are sent where the objects of the
// same name in homes send.
func (e *editor) learnHomes(objects, homes map[string]*sentObject) {
	for name, o := range objects {
		home := homes[name]
		if home == nil || home != o && o.item {
			continue
		}
		for _, s := range o.secrets {
			e.homes[s.node] = append(e.homes[s.node], home)
		}
	}
}

// isAway tells whether the secret s of the object o, called name, would be sent
// somewhere it was not sent before, by this object or, as in a list that was put in
// another order, by the one it was in.
func (e *editor) isAway(name string, o *sentObject, s sentSecret) bool {
	if e.fresh[s.node] && !s.ref || e.confirmed && s.ref {
		return false
	}
	if from, put := e.guard.placed[s.node]; put {
		return !e.sameAsSource(name, o, from)
	}
	return !slices.ContainsFunc(e.homes[s.node], func(home *sentObject) bool { return sameDest(home, o) })
}

// noteDestinations remembers the op at which a secret was first away.
func (e *editor) noteDestinations() {
	for name, o := range sendObjects(e.doc, tableIDs(e.table)) {
		for _, s := range o.secrets {
			if _, seen := e.away[s.node]; !seen && e.isAway(name, o, s) {
				e.away[s.node] = e.index
			}
		}
	}
}

// checkDestinations refuses the request when an object holds a secret that the
// request did not write and that was not sent where the object sends: the secret
// is entered again. A reference is a secret here, in any setting, and is never
// written by a request, so it is always entered again, as the value, unless the
// request carries the right password (confirmed).
func (e *editor) checkDestinations() error {
	var paths [][]any
	index := -1
	for name, o := range sendObjects(e.doc, tableIDs(e.table)) {
		for _, s := range o.secrets {
			if !e.isAway(name, o, s) {
				continue
			}
			if at := e.away[s.node]; index < 0 || at < index {
				index = at
			}
			paths = append(paths, s.path)
		}
	}
	if index < 0 {
		return nil
	}
	slices.SortFunc(paths, func(a, b []any) int { return strings.Compare(pathText(a), pathText(b)) })
	return &SecretNeededError{Index: index, Paths: paths}
}

// sameAsSource tells whether o sends where it did in the place a reference was
// put back from: the running config, or the draft.
func (e *editor) sameAsSource(name string, o *sentObject, from uint8) bool {
	for i, bit := range [...]uint8{stoodDraft, stoodRunning} {
		if was := e.before[i][name]; from&bit != 0 && was != nil && sameDest(was, o) {
			return true
		}
	}
	return false
}

// heldValues are the values of the running config that a write is checked
// against: a value the file already has is left alone, in the setting it is in.
func heldValues(running []byte) map[string]bool {
	held := map[string]bool{}
	var collect func(n *yaml.Node, path []any)
	collect = func(n *yaml.Node, path []any) {
		if n == nil {
			return
		}
		switch n.Kind {
		case yaml.ScalarNode:
			held[heldKey(path, n.Value)] = true
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				collect(n.Content[i+1], append(slicesClip(path), n.Content[i].Value))
			}
		case yaml.SequenceNode:
			for i, child := range n.Content {
				collect(child, append(slicesClip(path), i))
			}
		}
	}
	collect(expandedRoot(running, false), nil)
	return held
}

// parseForEdit reads data as a document with a mapping at its root. Nothing is
// an empty mapping.
func parseForEdit(data []byte) (*yaml.Node, error) {
	document, extra, err := parseDocument(data)
	if err != nil && needsVariables(data) {
		return nil, errors.New("it can only be read after its variables are filled in: " + yamlProblem(err) + ". Edit the file and put quotes around the values that hold a variable")
	}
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

// marshalDoc writes the whole tree with two spaces of indent. It is what the
// edit falls back to when the text it came from cannot be followed; the usual
// way to write an edit is splice, which keeps what was not edited as it was.
func marshalDoc(doc *yaml.Node, crlf bool) ([]byte, error) {
	out, err := encode(doc, 2)
	if err != nil {
		return nil, err
	}
	if crlf {
		out = bytes.ReplaceAll(out, []byte("\n"), []byte("\r\n"))
	}
	return out, nil
}

// encode is n as the YAML library writes it, in the style each text of it can be
// written in without a change. n is left as it was.
func encode(n *yaml.Node, indent int) ([]byte, error) {
	n = pristine(n, map[*yaml.Node]*yaml.Node{})
	plainMergeKeys(n)
	exactStyles(n, false)
	lineComments(n)
	return encodeAsIs(n, indent)
}

// lineComments puts each comment that stands after something where the library writes it
// there. It writes one of a key before a value in { } or [ ], as an empty one is, or
// before an anchor, where the value cannot be read then, and one of a block at the next
// line that has none.
func lineComments(n *yaml.Node) {
	for i, child := range n.Content {
		block := (child.Kind == yaml.MappingNode || child.Kind == yaml.SequenceNode) && len(child.Content) > 0 && child.Style&yaml.FlowStyle == 0
		var key *yaml.Node
		comment := child.LineComment
		if n.Kind == yaml.MappingNode {
			if i%2 == 0 {
				continue
			}
			key = n.Content[i-1]
			comment = strings.TrimSpace(key.LineComment + " " + comment)
			key.LineComment = ""
		}
		switch child.LineComment = ""; {
		case !block:
			child.LineComment = comment
		case key != nil && child.Anchor == "":
			key.LineComment = comment
		case comment != "":
			child.Content[0].HeadComment = strings.TrimSpace(comment + "\n" + child.Content[0].HeadComment)
		}
		lineComments(child)
		if block && key == nil {
			// What is said above the first line of an item belongs above its dash.
			first := child.Content[0]
			child.HeadComment = strings.TrimSpace(child.HeadComment + "\n" + first.HeadComment)
			first.HeadComment = ""
		}
	}
}

func encodeAsIs(n *yaml.Node, indent int) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(indent)
	if err := enc.Encode(n); err != nil {
		return nil, err
	}
	err := enc.Close()
	return buf.Bytes(), err
}

// exactStyles gives every text under n a style in which the YAML library writes
// what it is. The library adds a line to some > blocks, loses the empty lines a
// block starts with, writes a block that starts with a tab so that it cannot be
// read, and writes an empty value inside { } or [ ] (flow) as text.
func exactStyles(n *yaml.Node, flow bool) {
	if n.Kind == yaml.ScalarNode {
		if flow && n.Style == 0 && n.Value == "" && n.ShortTag() == "!!null" {
			n.Value = "null"
		}
		if n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 || n.Style == 0 && strings.Contains(n.Value, "\n") {
			other := n.Style &^ (yaml.LiteralStyle | yaml.FoldedStyle)
			for _, style := range []yaml.Style{n.Style, other | yaml.LiteralStyle, other | yaml.DoubleQuotedStyle} {
				if n.Style = style; writtenExactly(n) {
					break
				}
			}
		}
	}
	for _, child := range n.Content {
		exactStyles(child, flow || n.Style&yaml.FlowStyle != 0)
	}
}

// writtenExactly tells whether a text, written in the style it has inside a
// mapping, is read as it is.
func writtenExactly(n *yaml.Node) bool {
	inside := func(value *yaml.Node) *yaml.Node {
		return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!str", Value: "key"}, value}}
	}
	text, err := encodeAsIs(inside(inside(&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: n.Value, Style: n.Style})), 2)
	var read struct {
		Key struct{ Key string }
	}
	return err == nil && yaml.Unmarshal(text, &read) == nil && read.Key.Key == n.Value
}

// readsAs tells whether text is read as the tree doc: the same names and values
// in the same order. Comments and layout do not count.
func readsAs(text []byte, doc *yaml.Node) bool {
	read, err := parseForEdit(text)
	return err == nil && sameValues(read, doc)
}

func sameValues(a, b *yaml.Node) bool {
	if a.Kind != b.Kind || a.ShortTag() != b.ShortTag() || a.Anchor != b.Anchor || len(a.Content) != len(b.Content) ||
		a.Value != b.Value && a.ShortTag() != "!!null" {
		return false
	}
	for i := range a.Content {
		if !sameValues(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
}

// Equivalent tells whether two config texts are the same file apart from its
// layout: the same values and the same comments. A change of a comment alone is
// a change.
func Equivalent(a, b []byte) bool {
	x, errX := parseForEdit(a)
	y, errY := parseForEdit(b)
	if errX != nil || errY != nil {
		return bytes.Equal(a, b)
	}
	return sameNodes(x, y)
}

func sameNodes(a, b *yaml.Node) bool {
	if a.Kind != b.Kind || a.Value != b.Value || a.ShortTag() != b.ShortTag() || a.Anchor != b.Anchor ||
		a.HeadComment != b.HeadComment || a.LineComment != b.LineComment || a.FootComment != b.FootComment || len(a.Content) != len(b.Content) {
		return false
	}
	for i := range a.Content {
		if !sameNodes(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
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

// stepsOf are the steps of a tree, wherever its list of them is written.
func stepsOf(root *yaml.Node) []*yaml.Node {
	steps := descend(root, []any{"Steps"})
	for steps != nil && steps.Kind == yaml.AliasNode {
		steps = steps.Alias
	}
	if steps == nil || steps.Kind != yaml.SequenceNode {
		return nil
	}
	return steps.Content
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
	for _, part := range path {
		if name, ok := part.(string); ok && strings.ContainsRune(name, 0) {
			return nil, e.fail("a name in a path holds a NUL character, which is not accepted")
		}
	}
	return path, nil
}

// copyNode is a copy of n with every alias in it worked out and no anchors. What an
// alias stands for is copied without its comments, which stay where they are.
func (e *editor) copyNode(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind == yaml.AliasNode {
		c, err := e.copyNode(n.Alias)
		if err == nil {
			eachComment(c, func(text *string, _ bool) { *text = "" })
			c.HeadComment, c.LineComment, c.FootComment = n.HeadComment, n.LineComment, n.FootComment
		}
		return c, err
	}
	if e.budget--; e.budget < 0 {
		return nil, e.fail("the config expands to too many values")
	}
	c := *n
	c.Anchor = ""
	e.copied(n, &c)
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
				// Put in the tree only when it was made.
				var c *yaml.Node
				if c, err = e.copyNode(child); err == nil {
					m.Content[i] = c
				}
			default:
				walk(child)
			}
		}
	}
	walk(e.doc)
	if err == nil {
		// The aliases are copies now: with one that is not, the anchor is still needed.
		n.Anchor = ""
	}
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
			// Its own merges first: one << of several sources would be kept, and the others lost.
			if err := e.inlineMerge(from); err != nil {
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

// lookup is the node of the draft at path, nil when there is none.
func (e *editor) lookup(path []any) *yaml.Node { return descend(e.doc.Content[0], path) }

// descend is the node that path leads to from n, nil when there is none. It
// changes nothing: an alias is followed and a merge is read, as the decoder does,
// and a key is found as written or in another case.
func descend(n *yaml.Node, path []any) *yaml.Node {
	for _, part := range path {
		for n != nil && n.Kind == yaml.AliasNode {
			n = n.Alias
		}
		if n == nil {
			return nil
		}
		switch key := part.(type) {
		case string:
			if n.Kind != yaml.MappingNode {
				return nil
			}
			keys, values := pairsOf(n, 0)
			found := -1
			for i, k := range keys {
				if k.Value == key {
					found = i
					break
				}
				if found < 0 && strings.EqualFold(k.Value, key) {
					found = i
				}
			}
			if found < 0 {
				return nil
			}
			n = values[found]
		case int:
			if n.Kind != yaml.SequenceNode || key >= len(n.Content) {
				return nil
			}
			n = n.Content[key]
		}
	}
	return n
}

// slot is the place the node at path is held, so that it can be replaced: a
// pointer into the Content of its parent. create makes what is missing; without
// it a path that leads nowhere gives nil. An alias on the way is made a copy
// and a mapping that merges is written out, so that what is changed is this
// spot only. A secret in a node on the way is untouched.
func (e *editor) slot(path []any, create bool) (**yaml.Node, error) {
	at := &e.doc.Content[0]
	for i, part := range path {
		node, err := e.own(at)
		if err != nil {
			return nil, err
		}
		if node.Kind == yaml.ScalarNode && node.ShortTag() == "!!null" && !create {
			// Nothing is there, so nothing is below it either.
			return nil, nil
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
				if len(node.Content) == 0 {
					node.Style &^= yaml.FlowStyle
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
	}
	_, err := e.own(at)
	return at, err
}

// own makes the node at a place that place's only: an alias becomes a copy, and what is an
// alias of it does too. What the caller changes in it changes nothing else.
func (e *editor) own(at **yaml.Node) (*yaml.Node, error) {
	if (*at).Kind == yaml.AliasNode {
		c, err := e.copyNode(*at)
		if err != nil {
			return nil, err
		}
		*at = c
	}
	if (*at).Anchor != "" {
		if err := e.freeAnchor(*at); err != nil {
			return nil, err
		}
	}
	return *at, nil
}

// fileText is a text of a page as the file has it. The loader reads two $ in a row
// as one, and a page holds what the program is given, so each two are written as
// four. A text with a ${ in it is the file's own already.
func fileText(value string) string {
	if strings.Contains(value, "${") {
		return value
	}
	return strings.ReplaceAll(value, "$$", "$$$$")
}

// shownText is a text of the file as a page has it: fileText the other way.
func shownText(inFile string) string {
	if strings.Contains(inFile, "${") {
		return inFile
	}
	return strings.ReplaceAll(inFile, "$$", "$")
}

// jsonNode makes the YAML node of a JSON value. {"$secret":"set"} is the
// kept marker.
func jsonNode(v any) (*yaml.Node, error) {
	n, err := nodeOf(v)
	if err != nil {
		return nil, err
	}
	return n, refuseLarge(n, 0)
}

// refuseLarge refuses a value that a request writes and that would take much time or
// memory to check: each level copies its path, and to expand a text costs its length
// for every $$ in it.
func refuseLarge(n *yaml.Node, depth int) error {
	switch {
	case depth > maxDepth:
		return fmt.Errorf("a value has more than %d levels of lists and objects", maxDepth)
	case len(n.Value) > maxText:
		return errors.New("one text is at most 64 KiB")
	case strings.Count(n.Value, "$$") > maxEscapes:
		return fmt.Errorf("one text may hold $$ at most %d times", maxEscapes)
	}
	for _, c := range n.Content {
		if err := refuseLarge(c, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func nodeOf(v any) (*yaml.Node, error) {
	switch v := v.(type) {
	case map[string]any:
		if isKeptValue(v) {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: keptTag}, nil
		}
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if k == "<<" {
				// The encoder would write it as a merge, which brings in keys the checks do not see.
				return nil, errors.New("a key cannot be called <<")
			}
			value, err := nodeOf(v[k])
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, value)
		}
		return n, nil
	case string:
		v = fileText(v)
		// The library's own way to make a node writes the text and reads it back, which
		// loses the empty lines it starts with. A line end that is not \n is one too.
		if strings.ContainsAny(v, "\n\r\u0085\u2028\u2029") {
			n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v, Style: yaml.LiteralStyle}
			exactStyles(n, false)
			return n, nil
		}
		var n yaml.Node
		err := n.Encode(v)
		return &n, err
	case []any:
		n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, item := range v {
			value, err := nodeOf(item)
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, value)
		}
		return n, nil
	case json.Number:
		// The number is written as it was sent, so that none of its digits are lost.
		text := v.String()
		if _, err := strconv.ParseInt(text, 10, 64); err == nil {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: text}, nil
		}
		if _, err := strconv.ParseUint(text, 10, 64); err == nil {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: text}, nil
		}
		f, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
			return nil, errors.New("a number is not a number the config can hold")
		}
		if strings.ContainsAny(text, ".eE") {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: text}, nil
		}
		return nil, errors.New("a whole number is too large for the config")
	case nil, bool, int, int64, float64:
		var n yaml.Node
		if err := n.Encode(v); err != nil {
			return nil, err
		}
		return &n, nil
	}
	return nil, fmt.Errorf("a value of type %T is not JSON", v)
}

// checkWrite checks a value an op is about to write at path, and makes the
// secrets it keeps. old is what is there now. What the value holds is marked as
// written by the client, but the secrets it keeps.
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
	if err := refuseMisread(val, pl.t, path, e.index); err != nil {
		return err
	}
	if err := e.conf.checkNode(val, pl, path, e.index); err != nil {
		return err
	}
	if err := e.checkKept(val, pl, path, old); err != nil {
		return err
	}
	if err := e.restoreKept(val, old, path); err != nil {
		return err
	}
	e.markFresh(val)
	return nil
}

// checkKept refuses a kept marker where a page was served none: it was, for a
// secret, for a key no setting has and for a value its setting cannot hold.
func (e *editor) checkKept(val *yaml.Node, pl place, path []any, old *yaml.Node) error {
	return walkPlaces(val, pl, path, func(s *yaml.Node, at place, where []any) error {
		if s.Tag != keptTag || at.secret || !at.known {
			return nil
		}
		if was := descend(old, where[len(path):]); was != nil && !holds(was, at.t) {
			return nil
		}
		return e.fail("%s is not a secret, so there is nothing to keep", pathText(where))
	})
}

// markFresh notes that the scalars under n were written by the client.
func (e *editor) markFresh(n *yaml.Node) {
	if n.Kind == yaml.ScalarNode && !e.kept[n] {
		e.fresh[n] = true
	}
	for _, child := range n.Content {
		e.markFresh(child)
	}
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
		if old == nil || old.Kind != yaml.ScalarNode || !literal(old) {
			return &SecretNeededError{Index: e.index, Paths: [][]any{slicesClip(path)}}
		}
		comments := *n
		*n = *old
		n.Anchor = ""
		n.HeadComment, n.LineComment, n.FootComment = comments.HeadComment, comments.LineComment, comments.FootComment
		e.kept[n] = true
		e.copied(old, n)
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			if err := e.restoreKept(n.Content[i+1], child(old, n.Content[i].Value), append(slicesClip(path), n.Content[i].Value)); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		was := itemsBefore(n, old, path)
		for i, item := range n.Content {
			if err := e.restoreKept(item, was[i], append(slicesClip(path), i)); err != nil {
				return err
			}
		}
	}
	return nil
}

// itemsBefore gives, for each item of the list n, the item of the list old at path whose
// secrets it keeps, or nil. It is the one in its place. In a list of another length or
// order it is the one that shows the same, when that is one item and no other item of n
// shows the same too: a guess would put a secret beside the values of another item.
func itemsBefore(n, old *yaml.Node, path []any) []*yaml.Node {
	was := make([]*yaml.Node, len(n.Content))
	if old == nil || old.Kind != yaml.SequenceNode {
		return was
	}
	pl, _ := placeOf(append(slicesClip(path), 0))
	before := make([]map[string]string, len(old.Content))
	for i, item := range old.Content {
		before[i] = shownValues(item, pl)
	}
	inPlace := len(n.Content) == len(old.Content)
	now := map[int]map[string]string{}
	for i, item := range n.Content {
		if !keeps(item) {
			continue
		}
		now[i] = shownValues(item, pl)
		// One that is more like another item than like the one in its place has moved.
		for k := 0; inPlace && k < len(before); k++ {
			inPlace = differences(now[i], before[k]) >= differences(now[i], before[i])
		}
	}
	if inPlace {
		return old.Content
	}
	keptBy := map[int][]int{}
	for i, shown := range now {
		var same []int
		for k := range before {
			if maps.Equal(shown, before[k]) {
				same = append(same, k)
			}
		}
		if len(same) == 1 {
			keptBy[same[0]] = append(keptBy[same[0]], i)
		}
	}
	for k, items := range keptBy {
		if len(items) == 1 {
			was[items[0]] = old.Content[k]
		}
	}
	return was
}

// keeps tells whether there is a kept marker in n.
func keeps(n *yaml.Node) bool { return keptTagged(n) || slices.ContainsFunc(n.Content, keeps) }

// shownValues are the values in n, which has the place pl, as a page shows them, by where
// they are in it.
func shownValues(n *yaml.Node, pl place) map[string]string {
	shown, budget := map[string]string{}, treeBudget
	whole := expandAliases(n, &budget, false)
	if whole == nil {
		return shown
	}
	(&keyCheck{misplaced: map[*yaml.Node]misplacedKey{}}).resolve(whole)
	maskTree(whole, pl.t, pl.where, pl.secret, false, nil)
	_ = walkPlaces(whole, pl, nil, func(s *yaml.Node, _ place, pos []any) error {
		shown[pathText(pos)] = s.Value
		if keptTagged(s) {
			shown[pathText(pos)] = keptTag
		}
		return nil
	})
	return shown
}

// differences is how many values are in only one of a and b, or not the same in both.
func differences(a, b map[string]string) int {
	n := len(b)
	for at, value := range a {
		if was, ok := b[at]; !ok {
			n++
		} else if was == value {
			n--
		}
	}
	return n
}

// put makes val the node in the slot. A scalar over a scalar is changed where
// it stands, so that its comments and the way it is written stay; one that is
// not changed is left alone.
func (e *editor) put(at **yaml.Node, val *yaml.Node) {
	old := *at
	if old == nil {
		*at = val
		return
	}
	if old.Kind == yaml.ScalarNode && val.Kind == yaml.ScalarNode {
		if old.Value != val.Value || old.ShortTag() != val.ShortTag() {
			old.Tag, old.Value, old.Style = val.Tag, val.Value, val.Style
		}
		e.fresh[old] = e.fresh[val]
		// One the client wrote has none, and the reference that was here may be back.
		if homes := e.homes[val]; homes != nil {
			e.homes[old] = homes
		}
		return
	}
	if old.Kind == yaml.SequenceNode && val.Kind == yaml.SequenceNode {
		e.putItems(old, val.Content)
		old.Tag, old.Style = val.Tag, val.Style
		return
	}
	keepComments(val, old)
	if old.Kind == val.Kind && old.Kind != yaml.AliasNode {
		// It stays the node the text has, so that what stands beside it stays too.
		*old = *val
		e.rewritten[old] = nil
		return
	}
	*at = val
}

// keepComments gives val, which takes the place of old, the comments around old where it
// has none of its own.
func keepComments(val, old *yaml.Node) {
	if val.HeadComment == "" {
		val.HeadComment = old.HeadComment
	}
	if val.LineComment == "" {
		val.LineComment = old.LineComment
	}
	if val.FootComment == "" {
		val.FootComment = old.FootComment
	}
}

// putItems makes items the items of the list old. An item that the list has already
// stays the node it is, with its comments. One that has none like it, and follows an
// item that was followed by one that is gone, is that one with a change.
func (e *editor) putItems(old *yaml.Node, items []*yaml.Node) {
	unused := map[string][]int{}
	budget := treeBudget
	for i, item := range old.Content {
		if whole := expandAliases(item, &budget, false); whole != nil {
			(&keyCheck{misplaced: map[*yaml.Node]misplacedKey{}}).resolve(whole)
			key := itemKey(whole)
			unused[key] = append(unused[key], i)
		}
	}
	at, used := make([]int, len(items)), make([]bool, len(old.Content))
	for j, item := range items {
		at[j] = -1
		if same := unused[itemKey(item)]; len(same) > 0 {
			at[j], unused[itemKey(item)] = same[0], same[1:]
			used[same[0]] = true
			e.sentAgain(old.Content[same[0]], item)
		}
	}
	list, before := make([]*yaml.Node, len(items)), -1
	for j, item := range items {
		i := at[j]
		// One with an anchor is left as it is, for its aliases.
		if next := before + 1; i < 0 && next < len(used) && !used[next] && (j == 0 || before >= 0) && old.Content[next].Anchor == "" {
			i, used[next] = next, true
			e.put(&old.Content[i], item)
		}
		if list[j] = item; i >= 0 {
			list[j] = old.Content[i]
		}
		before = i
	}
	old.Content = list
}

// sentAgain notes that a client sent n, which stays, as val: a secret that it typed again
// is one it typed.
func (e *editor) sentAgain(n, val *yaml.Node) {
	switch {
	case n.Kind != val.Kind:
	case n.Kind == yaml.ScalarNode:
		e.put(&n, val)
	case n.Kind == yaml.MappingNode:
		for i := 0; i+1 < len(val.Content); i += 2 {
			if at := pairIndex(n, val.Content[i].Value); at >= 0 {
				e.sentAgain(n.Content[at+1], val.Content[i+1])
			}
		}
	default:
		for i := range min(len(n.Content), len(val.Content)) {
			e.sentAgain(n.Content[i], val.Content[i])
		}
	}
}

// itemKey is the value of n as a text, the same for a mapping in another order.
func itemKey(n *yaml.Node) string {
	parts := make([]string, 0, len(n.Content)+1)
	for i := 0; i < len(n.Content); i++ {
		part := itemKey(n.Content[i])
		if n.Kind == yaml.MappingNode && i+1 < len(n.Content) {
			i++
			part += itemKey(n.Content[i])
		}
		parts = append(parts, part)
	}
	if n.Kind == yaml.MappingNode {
		slices.Sort(parts)
	}
	return fmt.Sprintf("%d%s%q(%s)", n.Kind, n.ShortTag(), n.Value, strings.Join(parts, ","))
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
	e.put(at, val)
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
	// Looking is not changing: nothing of the tree is touched (an alias copied, an
	// anchor freed, a merge written out) until there is something to take away.
	if e.lookup(path) == nil {
		return nil
	}
	parent, err := e.slot(path[:len(path)-1], false)
	if err != nil || parent == nil {
		return err
	}
	m := *parent
	if m.Kind != yaml.MappingNode {
		return nil
	}
	// What a merge brings in, or the same key in another case, would take its place.
	for descend(m, []any{last}) != nil {
		k := pairIndex(m, last)
		if k < 0 {
			if err := e.inlineMerge(m); err != nil {
				return err
			}
			continue
		}
		m.Content = slices.Delete(m.Content, k, k+2)
	}
	e.pruneEmpty(path[:len(path)-1])
	return nil
}

// inRunning says whether the running config holds something at the draft path.
// A step is found by its identity: one added in the draft is not in it.
func (e *editor) inRunning(path []any) bool {
	if len(path) >= 2 && isSteps(path[0]) {
		i, ok := path[1].(int)
		if !ok || i >= len(e.table.Steps) {
			return false
		}
		k, ok := runningIndex(e.table.Steps[i].RunningID)
		if !ok {
			return false
		}
		path = append([]any{path[0], k}, path[2:]...)
	}
	return descend(e.run, path) != nil
}

// pruneEmpty takes away what an op has left empty at path and above it: a list
// or a mapping with nothing in it that the running config does not have, so that
// undoing an addition leaves the draft as the running config was. One that the
// running config holds empty is kept as it is. path is where an op took the last
// of something away; every node on it is already this draft's own.
//
// A step is found in the running config by its identity; an item of any other
// list has none, and its place in the draft is not its place in the running
// config once an item was inserted or moved before it. So pruning stops at a
// path that goes through such an item: what is left is kept, never taken away
// by mistake.
func (e *editor) pruneEmpty(path []any) {
	for len(path) > 0 && !throughItem(path) {
		n := e.lookup(path)
		if n == nil || (n.Kind != yaml.SequenceNode && n.Kind != yaml.MappingNode) || len(n.Content) != 0 || e.inRunning(path) {
			return
		}
		key, ok := path[len(path)-1].(string)
		if !ok {
			return
		}
		parent := e.lookup(path[:len(path)-1])
		if parent == nil || parent.Kind != yaml.MappingNode {
			return
		}
		k := pairIndex(parent, key)
		if k < 0 {
			return
		}
		rest := *parent
		rest.Content = slices.Concat(parent.Content[:k], parent.Content[k+2:])
		if descend(&rest, []any{key}) != nil {
			// A merge has it too, with something in it.
			return
		}
		parent.Content = rest.Content
		path = path[:len(path)-1]
	}
}

// throughItem tells whether path goes through an item of a list that is not a step.
func throughItem(path []any) bool {
	for i, part := range path {
		if _, ok := part.(int); ok && (i != 1 || !isSteps(path[0])) {
			return true
		}
	}
	return false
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
	return descend(e.run, path), nil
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
		if _, isItem := path[len(path)-1].(int); isItem {
			return e.fail("%s is not in the running config, so there is nothing to put back", pathText(path))
		}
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
	e.put(at, val)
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
	n := *at
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null" {
		n.Kind, n.Tag, n.Value, n.Style = yaml.SequenceNode, "!!seq", "", 0
	}
	if n.Kind != yaml.SequenceNode {
		return nil, e.fail("%s is not a list", pathText(path))
	}
	if len(n.Content) == 0 {
		// An empty one can only be written as [ ]; what is put in it is not.
		n.Style &^= yaml.FlowStyle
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
	e.pruneEmpty(path)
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
	e.lifted[item] = true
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
	e.lifted[step] = true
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
	e.pruneEmpty([]any{"Steps"})
	return nil
}

func (e *editor) revertStep(id string) error {
	list, err := e.stepList()
	if err != nil {
		return err
	}
	e.whole = true
	at := e.table.indexOf(id)
	if strings.HasPrefix(id, "n") {
		if at < 0 {
			return e.fail("there is no step %s", id)
		}
		list.Content = slices.Delete(list.Content, at, at+1)
		e.table.Steps = slices.Delete(e.table.Steps, at, at+1)
		e.pruneEmpty([]any{"Steps"})
		return nil
	}
	k, ok := runningIndex(id)
	runSteps := stepsOf(e.runDoc.Content[0])
	if !ok || k >= len(runSteps) {
		return e.fail("there is no running step %s", id)
	}
	// It goes after the nearest running step before it that is in its place, or first.
	to, moved := 0, e.table.movedSet()
	for j := k - 1; j >= 0; j-- {
		if i := e.table.indexOf(runningStepID(j)); i >= 0 && !moved[i] {
			to = i + 1
			break
		}
	}
	entry := StepEntry{ID: id, RunningID: id}
	var over *yaml.Node
	if at < 0 {
		// Deleted: it comes back.
		e.table.Deleted = slices.DeleteFunc(e.table.Deleted, func(d string) bool { return d == id })
	} else {
		// A step that is where it belongs keeps its place; one that was moved goes back.
		if !moved[at] {
			to, over = at, list.Content[at]
			if again := e.back[over]; again != nil {
				over = again.over
			}
		} else if at < to {
			to--
		}
		entry = e.table.Steps[at]
		entry.Moved = false
		list.Content = slices.Delete(list.Content, at, at+1)
		e.table.Steps = slices.Delete(e.table.Steps, at, at+1)
	}
	was, err := e.runningStep(k)
	if err != nil {
		return err
	}
	if e.running != nil {
		e.back[was] = &putBack{in: e.running, index: k, over: over}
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
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var doc yaml.Node
	dec := yaml.NewDecoder(strings.NewReader(text))
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		err = syntaxError([]byte(text), err)
		return &YAMLError{Index: e.index, Line: errorLine(err), Message: yamlProblem(err)}
	}
	sent := commentCount(text, &doc)
	var step *yaml.Node
	switch {
	case len(doc.Content) == 0:
		// There is nothing in the text to tie its comments to.
		step = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", HeadComment: strings.Join(commentsOfGap(strings.Split(text, "\n")), "\n")}
	default:
		step = doc.Content[0]
		joined := func(comments ...string) string {
			return strings.Join(slices.DeleteFunc(comments, func(c string) bool { return c == "" }), "\n\n")
		}
		// What is said above the step is tied to the text, to the step or to its first key.
		above := []string{doc.HeadComment, step.HeadComment}
		if step.Kind == yaml.MappingNode && len(step.Content) > 0 {
			above = append(above, step.Content[0].HeadComment)
			step.Content[0].HeadComment = ""
			// So are the last ones, after an empty line, which are of its last key here.
			last := step.Content[len(step.Content)-2]
			last.FootComment = joined(last.FootComment, doc.FootComment)
		}
		step.HeadComment = joined(above...)
	}
	if err := refuseLarge(step, 0); err != nil {
		return e.fail("%s", err)
	}
	if err := refuseUnsafe(step, e.index); err != nil {
		return err
	}
	if step.Kind != yaml.MappingNode {
		return &YAMLError{Index: e.index, Line: step.Line, Message: "a step is a mapping"}
	}
	var next yaml.Node
	if err := dec.Decode(&next); !errors.Is(err, io.EOF) {
		return &YAMLError{Index: e.index, Line: next.Line, Message: "a step is one YAML document"}
	}
	// What a page was served of the step is not the file's text, so saving it
	// unchanged writes nothing.
	if served, ok := e.servedStep(list.Content[index]); ok && strings.TrimSpace(served) == strings.TrimSpace(text) {
		return nil
	}
	at := &list.Content[index]
	shown := e.shownStep(*at)
	old := *at
	for old.Kind == yaml.AliasNode {
		old = old.Alias
	}
	restoreComments(step, shown)
	if (*at).Anchor != "" {
		if err := e.freeAnchor(*at); err != nil {
			return err
		}
	}
	path := []any{"Steps", index}
	if err := e.checkNode(step, place{t: reflect.TypeFor[ProcessingStep](), known: true}, path, old); err != nil {
		return err
	}
	step.Anchor = ""
	keepComments(step, shown)
	change := commentChange(e.rewritten[old], shown, step, sent)
	e.put(at, step)
	e.rewritten[*at] = change
	return nil
}

// commentChange is what a request did to the comment lines of a step, which a page was
// shown and sent back as now, with what one before it did. sent is those of its text.
func commentChange(before *rewrite, shown, now *yaml.Node, sent map[string]int) *rewrite {
	count := func(n *yaml.Node) map[string]int {
		text, err := encode(n, 4)
		if err != nil {
			return nil
		}
		return commentsOf(string(text))
	}
	change := &rewrite{taken: map[string]int{}, brought: map[string]int{}}
	if before != nil {
		maps.Copy(change.taken, before.taken)
		maps.Copy(change.brought, before.brought)
	}
	had, written := count(shown), count(now)
	for line, times := range written {
		if more := times - had[line]; more > 0 {
			back := min(more, change.taken[line])
			change.taken[line] -= back
			change.brought[line] += more - back
		}
	}
	for line, times := range had {
		// One that the library read into nothing was sent all the same.
		if less := times - max(written[line], sent[line]); less > 0 {
			back := min(less, change.brought[line])
			change.brought[line] -= back
			change.taken[line] += less - back
		}
	}
	return change
}

// shownStep is the step as a page is shown it, but with its secrets: what it has aliases
// for is written out, and it has only the comments in its lines.
func (e *editor) shownStep(step *yaml.Node) *yaml.Node {
	budget := treeBudget
	shown := expandAliases(step, &budget, true)
	if shown == nil {
		return &yaml.Node{}
	}
	(&keyCheck{misplaced: map[*yaml.Node]misplacedKey{}}).resolve(shown)
	in, i := e.steps, -1
	if b := e.back[step]; b != nil {
		in, i = b.in, b.index
	} else if in != nil {
		i = slices.Index(in.list.Content, e.orig[step])
	}
	if i >= 0 {
		in.ownComments(shown, i, e.rewritten[step])
	}
	return shown
}

// servedStep is the YAML a page was shown for the step, when it is as it was.
func (e *editor) servedStep(step *yaml.Node) (string, bool) {
	i := slices.Index(stepsOf(e.was.Content[0]), e.orig[step])
	if i < 0 || !sameNodes(step, e.orig[step]) {
		return "", false
	}
	root := maskedRoot([]byte(e.text), nil, true)
	if root == nil {
		return "", false
	}
	return strings.ReplaceAll(stepTexts(root)[i], "\r\n", "\n"), true
}

// secretGroup is a comment line that names a secret setting with a value, and
// the lines under it that belong to the value.
type secretGroup struct {
	name  string
	lines []string
}

// secretLine says the name of the secret setting a comment line holds a value
// of, and the value.
func secretLine(line string) (name, value string, ok bool) {
	m := secretNames().FindStringSubmatchIndex(line)
	if m == nil {
		return "", "", false
	}
	name = strings.Trim(strings.TrimRight(strings.TrimSpace(line[m[4]:m[5]]), ":"), `"' `)
	return strings.ToLower(name), strings.TrimSpace(line[m[6]:m[7]]), true
}

// eachComment calls visit with every comment under n, in the order they are written.
// ofLine is set for one that stands after a value.
func eachComment(n *yaml.Node, visit func(text *string, ofLine bool)) {
	visit(&n.HeadComment, false)
	visit(&n.LineComment, true)
	for _, child := range n.Content {
		eachComment(child, visit)
	}
	visit(&n.FootComment, false)
}

// restoreComments puts back what the file says in the comment lines of step
// that the page was served as !kept, each from the line of the same setting, in
// the same order, in the step as it was shown. One that has no line to come from is
// left as given.
func restoreComments(step, shown *yaml.Node) {
	queue := map[string][]secretGroup{}
	eachComment(shown, func(text *string, _ bool) {
		lines := strings.Split(*text, "\n")
		for i := 0; i < len(lines); i++ {
			name, _, ok := secretLine(lines[i])
			if !ok {
				continue
			}
			group := secretGroup{name: name, lines: []string{lines[i]}}
			for i+1 < len(lines) && commentIndent(lines[i+1]) > commentIndent(lines[i]) && strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(lines[i+1]), "#")) != "" {
				i++
				group.lines = append(group.lines, lines[i])
			}
			queue[name] = append(queue[name], group)
		}
	})
	eachComment(step, func(text *string, _ bool) {
		if *text == "" {
			return
		}
		lines := strings.Split(*text, "\n")
		var out []string
		for i := 0; i < len(lines); i++ {
			name, value, ok := secretLine(lines[i])
			if !ok || value != keptTag || len(queue[name]) == 0 {
				out = append(out, lines[i])
				continue
			}
			out = append(out, queue[name][0].lines...)
			queue[name] = queue[name][1:]
			for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) == "#"+keptTag {
				i++
			}
		}
		*text = strings.Join(out, "\n")
	})
}

// refuseUnsafe says what is wrong with YAML a client wrote that has an anchor,
// an alias, a merge key or a tag of a kind that is not text, a number or a list
// or map: the first has nothing to refer to, the others make a value that is
// not what the check of it reads (a !!binary that decodes to a path, a merge
// that brings in a path from elsewhere).
func refuseUnsafe(n *yaml.Node, index int) error {
	switch {
	case n.Kind == yaml.AliasNode:
		return &YAMLError{Index: index, Line: n.Line, Message: "an alias is not accepted: write the value out"}
	case n.Anchor != "":
		return &YAMLError{Index: index, Line: n.Line, Message: "an anchor is not accepted"}
	case n.Kind == yaml.ScalarNode && n.Value == "<<" && n.ShortTag() == "!!merge":
		return &YAMLError{Index: index, Line: n.Line, Message: "a merge key is not accepted: write the keys out"}
	case n.Kind == yaml.ScalarNode && n.Tag != keptTag && !plainTags[n.ShortTag()]:
		return &YAMLError{Index: index, Line: n.Line, Message: "the tag " + n.Tag + " is not accepted: a value is text, a number or yes or no"}
	case n.Kind == yaml.MappingNode && n.ShortTag() != "!!map", n.Kind == yaml.SequenceNode && n.ShortTag() != "!!seq":
		return &YAMLError{Index: index, Line: n.Line, Message: "the tag " + n.Tag + " is not accepted"}
	}
	for _, c := range n.Content {
		if err := refuseUnsafe(c, index); err != nil {
			return err
		}
	}
	return nil
}

// refuseMisread refuses what the checks of an edit and the loader would read
// differently in n, which a request writes at path as a value of type t (nil when
// nothing is known of it). Of a setting written twice in one mapping, in the same or
// another case, the loader takes one, so the other would only stand in the way of
// the checks. A NUL ends the text for what looks for a ${NAME} in it, and not for
// the loader.
func refuseMisread(n *yaml.Node, t reflect.Type, path []any, index int) error {
	fail := func(at *yaml.Node, format string, args ...any) error {
		if at.Line > 0 {
			return &YAMLError{Index: index, Line: at.Line, Message: fmt.Sprintf(format, args...)}
		}
		return opErr(index, format, args...)
	}
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch n.Kind {
	case yaml.ScalarNode:
		if strings.ContainsRune(n.Value, 0) {
			return fail(n, "%s holds a NUL character, which is not accepted", pathText(path))
		}
	case yaml.SequenceNode:
		var of reflect.Type
		if t != nil && (t.Kind() == reflect.Slice || t.Kind() == reflect.Array) {
			of = t.Elem()
		}
		for i, child := range n.Content {
			if err := refuseMisread(child, of, append(slicesClip(path), i), index); err != nil {
				return err
			}
		}
	case yaml.MappingNode:
		var ms []member
		if t != nil && t.Kind() == reflect.Struct {
			ms = members(t, "")
		}
		written := map[string]string{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			key := n.Content[i]
			at := append(slicesClip(path), key.Value)
			if err := refuseMisread(key, nil, path, index); err != nil {
				return err
			}
			var of reflect.Type
			if m, ok := find(ms, key.Value); ok {
				if first, twice := written[m.Name]; twice {
					return fail(key, "%s and %s are the same setting: keep one of them", first, pathText(at))
				}
				written[m.Name] = key.Value
				of = m.Field.Type
			} else if t != nil && t.Kind() == reflect.Map {
				of = t.Elem()
			}
			if err := refuseMisread(n.Content[i+1], of, at, index); err != nil {
				return err
			}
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
					var written *yaml.Node
					if written, err = e.copyNode(c); err == nil {
						n.Content[i] = written
					}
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
