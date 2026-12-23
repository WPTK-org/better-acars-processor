package config

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"gomodules.xyz/envsubst/parse"
	"gopkg.in/yaml.v3"
)

// A session may not write a reference. A value that is ${NAME}, $NAME or file:PATH
// is read by the program when it loads the config, and what it stands for goes
// wherever the object it is in sends. If an op could write one, a session that
// chooses where a step sends could name a variable of the service's environment
// or a file in the config folder, and have the content posted there without ever
// seeing it. So every reference in the tree after an op must be one that stood,
// with the same text, where it stands (a step by its id, a list item as it was
// moved), in the running config or in the draft as it was before the request.

// referenceMessage is what a person is told. The forms show it as it is.
const referenceMessage = "A value that is read from an environment variable or a file is written in the config file itself, not here. Enter the value instead."

// ReferenceError is an op that would write a reference.
type ReferenceError struct {
	Index int
	Path  []any
}

func (e *ReferenceError) Error() string { return referenceMessage }

// holdsEnvRef tells whether the loader would expand text: it names an
// environment variable in any of the forms envsubst reads. Text that cannot be
// read as one is taken for a reference too, so that nothing is let through for
// being malformed.
func holdsEnvRef(text string) bool {
	if !strings.Contains(text, "$") {
		return false
	}
	tree, err := parse.Parse(text)
	if err != nil {
		return true
	}
	return !onlyText(tree.Root)
}

func onlyText(n parse.Node) bool {
	switch n := n.(type) {
	case *parse.TextNode:
		return true
	case *parse.ListNode:
		for _, c := range n.Nodes {
			if !onlyText(c) {
				return false
			}
		}
		return true
	}
	return false
}

// isRef tells whether a value is read from the environment or from a file.
func isRef(text string) bool {
	return strings.HasPrefix(text, secretFilePrefix) || holdsEnvRef(text)
}

// walkTree calls visit for every node under n with the config path it is at: a
// key is visited at the path of the value it names, with key true. Aliases are
// followed only when follow is set. It stops with false when the tree is larger
// than the budget.
func walkTree(n *yaml.Node, follow bool, visit func(n *yaml.Node, path []any, key bool)) bool {
	budget := treeBudget
	var walk func(n *yaml.Node, path []any, key bool, depth int) bool
	walk = func(n *yaml.Node, path []any, key bool, depth int) bool {
		if budget--; budget < 0 || depth > 64 {
			return false
		}
		if n.Kind == yaml.AliasNode && follow && n.Alias != nil {
			return walk(n.Alias, path, key, depth+1)
		}
		visit(n, path, key)
		switch n.Kind {
		case yaml.DocumentNode, yaml.SequenceNode:
			for i, c := range n.Content {
				at := path
				if n.Kind == yaml.SequenceNode {
					at = append(slicesClip(path), i)
				}
				if !walk(c, at, false, depth+1) {
					return false
				}
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				k, v := n.Content[i], n.Content[i+1]
				if isMerge(k) {
					// What is merged is at the place of the mapping that merges it.
					for _, source := range mergeSources(v) {
						if !walk(source, path, false, depth+1) {
							return false
						}
					}
					continue
				}
				at := append(slicesClip(path), k.Value)
				if !walk(k, at, true, depth+1) || !walk(v, at, false, depth+1) {
					return false
				}
			}
		}
		return true
	}
	return walk(n, nil, false, 0)
}

// mergeSources are the mappings a merge key brings in.
func mergeSources(v *yaml.Node) []*yaml.Node {
	if v.Kind == yaml.SequenceNode {
		return v.Content
	}
	return []*yaml.Node{v}
}

// placeKey names where a reference stands: a step by its id, so that it is found
// where the step moved to, and the rest of the path as written, in lower case.
func placeKey(path []any, ids []string, key bool, text string) string {
	var b strings.Builder
	for i, part := range path {
		switch p := part.(type) {
		case int:
			if i == 1 && isSteps(path[0]) && p < len(ids) {
				fmt.Fprintf(&b, "[%s]", ids[p])
			} else {
				fmt.Fprintf(&b, "[%d]", p)
			}
		default:
			b.WriteByte('.')
			b.WriteString(strings.ToLower(fmt.Sprint(p)))
		}
	}
	if key {
		b.WriteString("#key")
	}
	return b.String() + "=" + text
}

// refGuard is what the references of a tree are checked against.
type refGuard struct {
	// origin is the nodes that held a reference before the request, with its text.
	// A copy of a node has its origin too.
	origin map[*yaml.Node]string
	// stood is the references the running config and the draft held, by place, and
	// in which of the two (stoodDraft, stoodRunning).
	stood map[string]uint8
	// placed is the nodes of the tree that are let in because their text stood at
	// their place, not because they were there: they count as put back from there.
	placed map[*yaml.Node]uint8
	// comments is the lines of comment that held one.
	comments map[string]bool
}

// Where a reference stood: in the draft, in the running config.
const (
	stoodDraft   uint8 = 1
	stoodRunning uint8 = 2
)

// readFiles are the path settings of a tree whose file is sent, with a value: they
// are held to the rules of a reference.
func readFiles(root *yaml.Node, ids []string) []sentSecret {
	var out []sentSecret
	for _, o := range sendObjects(root, ids) {
		for _, s := range o.secrets {
			if s.reads {
				out = append(out, s)
			}
		}
	}
	return out
}

// fileWord is a file: that starts a word: the commented-out form of a secret.
var fileWord = regexp.MustCompile(`(^|[^A-Za-z0-9_])file:`)

// commentRefs calls visit with the lines of a comment that hold a reference.
func commentRefs(text string, visit func(line string)) {
	if text == "" {
		return
	}
	for line := range strings.SplitSeq(text, "\n") {
		if holdsEnvRef(line) || fileWord.MatchString(line) {
			visit(line)
		}
	}
}

// learn notes the references of a tree: those of ids' steps by place, and the
// nodes. Ids are the ids of the steps of the tree, in order.
func (g *refGuard) learn(root *yaml.Node, ids []string, follow, nodes bool, from uint8) {
	walkTree(root, follow, func(n *yaml.Node, path []any, key bool) {
		if n.Kind == yaml.ScalarNode && n.Tag != keptTag && isRef(n.Value) {
			g.stood[placeKey(path, ids, key, n.Value)] |= from
			if nodes {
				g.origin[n] = n.Value
			}
		}
		for _, text := range [...]string{n.HeadComment, n.LineComment, n.FootComment} {
			commentRefs(text, func(line string) { g.comments[line] = true })
		}
	})
	for _, s := range readFiles(root, ids) {
		g.stood[placeKey(s.path, ids, false, s.node.Value)] |= from
		if nodes {
			g.origin[s.node] = s.node.Value
		}
	}
}

// newRefGuard notes what the running config and the draft hold. draft is nil when
// there is none.
func (e *editor) startGuard(draftIDs, runningIDs []string) {
	g := &refGuard{origin: map[*yaml.Node]string{}, stood: map[string]uint8{}, placed: map[*yaml.Node]uint8{}, comments: map[string]bool{}}
	g.learn(e.doc, draftIDs, true, false, stoodDraft)
	g.learn(e.doc, draftIDs, false, true, stoodDraft)
	g.learn(e.runDoc, runningIDs, true, false, stoodRunning)
	g.learn(e.runDoc, runningIDs, false, true, stoodRunning)
	if e.run != nil {
		g.learn(e.run, runningIDs, false, true, stoodRunning)
	}
	e.guard = g
}

// copied notes that a copy of a node is as good as the node.
func (e *editor) copied(from, to *yaml.Node) {
	if e.guard == nil {
		return
	}
	if text, ok := e.guard.origin[from]; ok {
		e.guard.origin[to] = text
	}
}

// admit tells whether a reference may be in the tree: it was there before the request,
// or its text stood at its place. In the second case it counts as put back from the
// place it stood, and checkDestinations asks for it again unless its object still
// sends where that one did.
func (e *editor) admit(n *yaml.Node, place string) bool {
	if e.guard.origin[n] == n.Value {
		return true
	}
	from := e.guard.stood[place]
	if from == 0 {
		return false
	}
	e.guard.placed[n] = from
	return true
}

// checkReferences refuses the draft when it holds a reference that was not
// there before the request.
func (e *editor) checkReferences() error {
	ids := tableIDs(e.table)
	var bad *ReferenceError
	refuse := func(path []any) {
		if bad == nil {
			bad = &ReferenceError{Index: e.index, Path: slicesClip(path)}
		}
	}
	e.guard.placed = map[*yaml.Node]uint8{}
	complete := walkTree(e.doc, false, func(n *yaml.Node, path []any, key bool) {
		if bad != nil {
			return
		}
		if n.Kind == yaml.ScalarNode && n.Tag != keptTag && isRef(n.Value) {
			if !e.admit(n, placeKey(path, ids, key, n.Value)) {
				refuse(path)
				return
			}
		}
		for _, text := range [...]string{n.HeadComment, n.LineComment, n.FootComment} {
			commentRefs(text, func(line string) {
				if !e.guard.comments[line] {
					refuse(path)
				}
			})
		}
	})
	for _, s := range readFiles(e.doc, ids) {
		if bad == nil && !e.admit(s.node, placeKey(s.path, ids, false, s.node.Value)) {
			refuse(s.path)
		}
	}
	if bad != nil {
		return bad
	}
	if !complete {
		return opErr(e.index, "the config expands to too many values")
	}
	return nil
}

// ReferenceSettings names the settings of a config whose value is read from the
// environment or a file, in the order the file has them, by their path with the
// numbers counted from 1: "Timezone", "Steps 2 Send Webhook URL". Only names
// are given, never a value.
func ReferenceSettings(data []byte) []string {
	doc, err := parseForEdit(data)
	if err != nil {
		return nil
	}
	var names []string
	seen := map[string]bool{}
	walkTree(doc, true, func(n *yaml.Node, path []any, key bool) {
		if key || n.Kind != yaml.ScalarNode || n.Tag == keptTag || !isRef(n.Value) {
			return
		}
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
		if name := strings.Join(parts, " "); name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	})
	return names
}
