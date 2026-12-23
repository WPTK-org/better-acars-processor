package config

import (
	"bytes"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// splicer writes an edited tree back into the text it was read from, so that the
// file differs from what the person wrote only where the edit is. A node that
// the edit did not touch is written as it was, with its blank lines, indent,
// list style, comment spacing and quoting. What the edit added, or changed in a
// way that cannot be done in place, is written by the YAML encoder, and only
// that node is reformatted: the indent width of the file is used, but a list
// whose dashes are not indented gets them indented inside the new node.
//
// Which node is which is known by the pointer: orig maps each node of the edited
// tree that was read from the text to the copy of it that was kept as it was.
// A node with no entry in orig is new.
type splicer struct {
	lines  []string
	orig   map[*yaml.Node]*yaml.Node
	indent int
	memo   map[*yaml.Node]bool
}

// pristine copies the tree n and says which copy is which node, so that the
// copy can be compared with n after n has been edited.
func pristine(n *yaml.Node, orig map[*yaml.Node]*yaml.Node) *yaml.Node {
	if c, ok := orig[n]; ok {
		return c
	}
	c := *n
	orig[n] = &c
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, child := range n.Content {
		c.Content[i] = pristine(child, orig)
	}
	if n.Alias != nil {
		c.Alias = pristine(n.Alias, orig)
	}
	return &c
}

// splice is the text of the edited tree t, a document, written over text, from
// which the document was read as was. ok is false when the text cannot be
// followed, in which case the caller writes the tree out whole.
func splice(text string, was, t *yaml.Node, orig map[*yaml.Node]*yaml.Node) (out string, ok bool) {
	if len(was.Content) != 1 || len(t.Content) != 1 {
		return "", false
	}
	s := &splicer{
		lines:  strings.Split(strings.TrimSuffix(text, "\n"), "\n"),
		orig:   orig,
		indent: indentOf(was),
		memo:   map[*yaml.Node]bool{},
	}
	if s.sameAs(t) {
		return text, true
	}
	if root := t.Content[0]; root.Kind != yaml.MappingNode || orig[root] != was.Content[0] {
		return "", false
	}
	lines, ok := s.patchMapping(was.Content[0], t.Content[0], 0, len(s.lines), false)
	if !ok {
		return "", false
	}
	out = strings.Join(lines, "\n")
	if strings.HasSuffix(text, "\n") {
		out += "\n"
	}
	return out, true
}

// indentOf is how far the file indents a mapping that is a value of a mapping.
func indentOf(n *yaml.Node) int {
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, value := n.Content[i], n.Content[i+1]
			if value.Kind == yaml.MappingNode && value.Style&yaml.FlowStyle == 0 && len(value.Content) > 0 && value.Line > key.Line {
				if d := value.Content[0].Column - key.Column; d >= 2 && d <= 9 {
					return d
				}
			}
		}
	}
	for _, child := range n.Content {
		if d := indentOf(child); d != 2 {
			return d
		}
	}
	return 2
}

// sameAs tells whether t, a node of the edited tree, is what it was read as,
// comments and layout included.
func (s *splicer) sameAs(t *yaml.Node) bool {
	if v, ok := s.memo[t]; ok {
		return v
	}
	p := s.orig[t]
	same := p != nil && t.Kind == p.Kind && t.Value == p.Value && t.Tag == p.Tag && t.Style == p.Style && t.Anchor == p.Anchor &&
		t.HeadComment == p.HeadComment && t.LineComment == p.LineComment && t.FootComment == p.FootComment &&
		len(t.Content) == len(p.Content) && (t.Alias == nil) == (p.Alias == nil)
	if same && t.Alias != nil {
		same = s.orig[t.Alias] == p.Alias
	}
	for i := 0; same && i < len(t.Content); i++ {
		same = s.orig[t.Content[i]] == p.Content[i] && s.sameAs(t.Content[i])
	}
	s.memo[t] = same
	return same
}

func blankLine(l string) bool { return strings.TrimSpace(l) == "" }

func commentLine(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), "#") }

// commentStart is where the comment lines directly above line begin, not above floor.
func (s *splicer) commentStart(line, floor int) int {
	for line > floor && commentLine(s.lines[line-1]) {
		line--
	}
	return line
}

// piece is the text of one entry of a mapping or one item of a list.
type piece struct {
	lines []string
	// blank is the blank lines the entry ended with where it was; fresh is set
	// for an entry the edit made.
	blank int
	fresh bool
	// last is set for the entry that was the last one.
	last bool
}

func trimBlank(lines []string) (kept []string, blank int) {
	kept = lines
	for len(kept) > 0 && blankLine(kept[len(kept)-1]) {
		kept = kept[:len(kept)-1]
		blank++
	}
	return kept, blank
}

// assemble writes the pieces in order. The blank lines between entries are those
// the file had between its entries, and those after the last are those it had
// after its last, wherever an entry has been moved to.
func assemble(preamble []string, pieces []piece, inter, lastTail int) []string {
	out := slices.Clone(preamble)
	for i, p := range pieces {
		body, _ := trimBlank(p.lines)
		out = append(out, body...)
		blank := inter
		switch {
		case i == len(pieces)-1:
			blank = lastTail
		case !p.fresh && !p.last:
			blank = p.blank
		}
		for range blank {
			out = append(out, "")
		}
	}
	return out
}

// spacing is the blank lines between the entries a file had, and after its last.
func spacing(pieces []piece) (inter, lastTail int) {
	for i, p := range pieces {
		switch {
		case i == len(pieces)-1:
			lastTail = p.blank
		case inter == 0:
			inter = p.blank
		}
	}
	return inter, lastTail
}

func spaces(n int) string { return strings.Repeat(" ", n) }

// render writes a node with the encoder, each line moved right by indent.
func (s *splicer) render(n *yaml.Node, indent int) ([]string, bool) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(s.indent)
	c := pristine(n, map[*yaml.Node]*yaml.Node{})
	plainMergeKeys(c)
	if enc.Encode(c) != nil || enc.Close() != nil {
		return nil, false
	}
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = spaces(indent) + l
		}
	}
	return lines, true
}

// token replaces the scalar that starts at column col of line, and is pv in the
// text, with tv.
func (s *splicer) token(line string, col int, pv, tv *yaml.Node) (string, bool) {
	if col > len(line) || pv.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 || tv.Anchor != pv.Anchor || tv.LineComment != pv.LineComment {
		return "", false
	}
	rest := line[col:]
	end := len(rest)
	switch {
	case rest == "":
		return "", false
	case rest[0] == '"':
		end = -1
		for i := 1; i < len(rest); i++ {
			if rest[i] == '\\' {
				i++
			} else if rest[i] == '"' {
				end = i + 1
				break
			}
		}
	case rest[0] == '\'':
		end = -1
		for i := 1; i < len(rest); i++ {
			if rest[i] == '\'' {
				if i+1 < len(rest) && rest[i+1] == '\'' {
					i++
					continue
				}
				end = i + 1
				break
			}
		}
	case rest[0] == '&' || rest[0] == '*' || rest[0] == '[' || rest[0] == '{' || rest[0] == '|' || rest[0] == '>':
		return "", false
	default:
		for i := 1; i < len(rest); i++ {
			if rest[i] == '#' && (rest[i-1] == ' ' || rest[i-1] == '\t') {
				end = i
				break
			}
		}
		end = len(strings.TrimRight(rest[:end], " \t"))
	}
	if end <= 0 {
		return "", false
	}
	var was yaml.Node
	if yaml.Unmarshal([]byte(rest[:end]), &was) != nil || len(was.Content) != 1 || was.Content[0].Kind != yaml.ScalarNode || was.Content[0].Value != pv.Value {
		return "", false
	}
	c := *tv
	c.HeadComment, c.LineComment, c.FootComment, c.Anchor = "", "", "", ""
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	if enc.Encode(&c) != nil || enc.Close() != nil {
		return "", false
	}
	text := strings.TrimSuffix(buf.String(), "\n")
	if text == "" || strings.Contains(text, "\n") {
		return "", false
	}
	return line[:col] + text + rest[end:], true
}

// patchMapping is the lines [lo, hi) of the text, which are the body of the block
// mapping p, written for t, the edited mapping. inline is set when the first key
// is on the line of a list dash.
func (s *splicer) patchMapping(p, t *yaml.Node, lo, hi int, inline bool) ([]string, bool) {
	n := len(p.Content) / 2
	if n == 0 || len(t.Content) == 0 || p.Style&yaml.FlowStyle != 0 || t.Style&yaml.FlowStyle != 0 || t.Kind != yaml.MappingNode {
		return nil, false
	}
	K := p.Content[0].Column - 1
	starts := make([]int, n+1)
	prev := lo - 1
	for i := range n {
		key := p.Content[2*i]
		line := key.Line - 1
		if key.Column-1 != K || line <= prev || line >= hi {
			return nil, false
		}
		switch {
		case i == 0 && inline:
			starts[i] = lo
			if line != lo || len(s.lines[lo]) < K {
				return nil, false
			}
		default:
			starts[i] = s.commentStart(line, max(prev+1, lo))
		}
		prev = line
	}
	starts[n] = hi
	prefix := ""
	if inline {
		prefix = s.lines[lo][:K]
	}
	region := func(i int) []string {
		r := slices.Clone(s.lines[starts[i]:starts[i+1]])
		if i == 0 && inline {
			r[0] = spaces(K) + r[0][K:]
		}
		return r
	}
	index := map[*yaml.Node]int{}
	var pieces []piece
	whole := make([]piece, n)
	for i := range n {
		r := region(i)
		kept, blank := trimBlank(r)
		whole[i] = piece{lines: kept, blank: blank, last: i == n-1}
		index[p.Content[2*i]] = i
	}
	inter, lastTail := spacing(whole)
	for j := 0; j+1 < len(t.Content); j += 2 {
		tk, tv := t.Content[j], t.Content[j+1]
		i, found := -1, false
		if pk := s.orig[tk]; pk != nil {
			i, found = index[pk]
		}
		var lines []string
		var ok bool
		switch {
		case found:
			lines, ok = s.patchEntry(p, i, tk, tv, region(i), starts[i], starts[i+1], K)
			if ok {
				pieces = append(pieces, piece{lines: lines, blank: whole[i].blank, last: i == n-1})
			}
		default:
			lines, ok = s.render(&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{tk, tv}}, K)
			if ok {
				pieces = append(pieces, piece{lines: lines, fresh: true})
			}
		}
		if !ok {
			return nil, false
		}
	}
	if len(pieces) == 0 {
		return nil, false
	}
	out := assemble(s.lines[lo:starts[0]], pieces, inter, lastTail)
	if inline {
		at := len(s.lines[lo:starts[0]])
		if len(out[at]) < K {
			return nil, false
		}
		out[at] = prefix + out[at][K:]
	}
	return out, true
}

// patchEntry is the lines of entry i of the mapping p, whose key and value are
// now tk and tv. r is its text and starts the line it begins at in the text.
func (s *splicer) patchEntry(p *yaml.Node, i int, tk, tv *yaml.Node, r []string, start, end, K int) ([]string, bool) {
	pk, pv := p.Content[2*i], p.Content[2*i+1]
	if s.sameAs(tk) && s.sameAs(tv) {
		return r, true
	}
	fresh := func() ([]string, bool) {
		return s.render(&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{tk, tv}}, K)
	}
	keyAt := pk.Line - 1 - start
	if !s.sameAs(tk) || s.orig[tv] != pv || keyAt < 0 || keyAt >= len(r) || pv.Kind != tv.Kind {
		return fresh()
	}
	switch pv.Kind {
	case yaml.ScalarNode:
		if pv.Line == pk.Line {
			if line, ok := s.token(r[keyAt], pv.Column-1, pv, tv); ok {
				r[keyAt] = line
				return r, true
			}
		}
	case yaml.MappingNode, yaml.SequenceNode:
		if pv.Line > pk.Line && pv.Style&yaml.FlowStyle == 0 && tv.Style&yaml.FlowStyle == 0 && tv.Anchor == pv.Anchor && tv.Tag == pv.Tag &&
			tv.LineComment == pv.LineComment && tv.HeadComment == pv.HeadComment && tv.FootComment == pv.FootComment {
			var inner []string
			var ok bool
			if pv.Kind == yaml.MappingNode {
				inner, ok = s.patchMapping(pv, tv, pk.Line, end, false)
			} else {
				inner, ok = s.patchSequence(pv, tv, pk.Line, end)
			}
			if ok {
				return append(slices.Clone(r[:keyAt+1]), inner...), true
			}
		}
	}
	return fresh()
}

// patchSequence is the lines [lo, hi) of the text, which are the items of the
// block list p, written for t, the edited list.
func (s *splicer) patchSequence(p, t *yaml.Node, lo, hi int) ([]string, bool) {
	n := len(p.Content)
	if n == 0 || len(t.Content) == 0 || p.Style&yaml.FlowStyle != 0 || t.Style&yaml.FlowStyle != 0 || t.Kind != yaml.SequenceNode {
		return nil, false
	}
	dashes := make([]int, n)
	starts := make([]int, n+1)
	D := -1
	prev := lo - 1
	for i, item := range p.Content {
		line, col := item.Line-1, item.Column-1
		if line <= prev || line >= hi || col > len(s.lines[line]) {
			return nil, false
		}
		before := s.lines[line][:col]
		dash := strings.Index(before, "-")
		if strings.Count(before, "-") != 1 || strings.TrimSpace(before) != "-" || (D >= 0 && dash != D) {
			return nil, false
		}
		D = dash
		dashes[i] = line
		starts[i] = s.commentStart(line, max(prev+1, lo))
		prev = line
	}
	starts[n] = hi
	index := map[*yaml.Node]int{}
	whole := make([]piece, n)
	for i, item := range p.Content {
		kept, blank := trimBlank(s.lines[starts[i]:starts[i+1]])
		whole[i] = piece{lines: kept, blank: blank, last: i == n-1}
		index[item] = i
	}
	inter, lastTail := spacing(whole)
	var pieces []piece
	for _, ti := range t.Content {
		i, found := -1, false
		if pi := s.orig[ti]; pi != nil {
			i, found = index[pi]
		}
		if !found {
			lines, ok := s.render(&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{ti}}, D)
			if !ok {
				return nil, false
			}
			pieces = append(pieces, piece{lines: lines, fresh: true})
			continue
		}
		lines, ok := s.patchItem(p.Content[i], ti, slices.Clone(s.lines[starts[i]:starts[i+1]]), starts[i], dashes[i], starts[i+1], D)
		if !ok {
			return nil, false
		}
		pieces = append(pieces, piece{lines: lines, blank: whole[i].blank, last: i == n-1})
	}
	return assemble(s.lines[lo:starts[0]], pieces, inter, lastTail), true
}

// patchItem is the lines of a list item that was pi and is now ti.
func (s *splicer) patchItem(pi, ti *yaml.Node, r []string, start, dash, end, D int) ([]string, bool) {
	if s.sameAs(ti) {
		return r, true
	}
	fresh := func() ([]string, bool) {
		return s.render(&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{ti}}, D)
	}
	if pi.Kind != ti.Kind || pi.Line-1 != dash {
		return fresh()
	}
	switch pi.Kind {
	case yaml.ScalarNode:
		if line, ok := s.token(r[dash-start], pi.Column-1, pi, ti); ok {
			r[dash-start] = line
			return r, true
		}
	case yaml.MappingNode:
		if pi.Style&yaml.FlowStyle == 0 && ti.Style&yaml.FlowStyle == 0 && ti.Anchor == pi.Anchor && ti.Tag == pi.Tag &&
			ti.HeadComment == pi.HeadComment && ti.LineComment == pi.LineComment && ti.FootComment == pi.FootComment {
			if inner, ok := s.patchMapping(pi, ti, dash, end, true); ok {
				return append(slices.Clone(r[:dash-start]), inner...), true
			}
		}
	}
	return fresh()
}
