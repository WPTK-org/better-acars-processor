package config

import (
	"math"
	"regexp"
	"slices"
	"sort"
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
//
// A comment line belongs to an entry when it is directly above it, at its column, or
// between its first line and its last that is no comment. It goes when the entry is
// taken away. Every other comment line stays, and so does each one of an entry that is
// written anew. The library ties comments to an entry by other rules, so of those in
// the tree only the ones that belong to the entry, or that the request brought, are
// written with it: see prune.
type splicer struct {
	lines []string
	// comment is set for the lines that are a comment and nothing else.
	comment []bool
	// last is the last line that each comment is on, alone or after a dash.
	last      map[string]int
	orig      map[*yaml.Node]*yaml.Node
	rewritten map[*yaml.Node]*rewrite
	indent    int
	memo      map[*yaml.Node]bool
}

// rewrite is what a request did to a node whose content it sent as a whole: how often
// it took each comment line out of what it was shown, and brought one in. own is set
// for one that is not in the text at all, whose comments are all its own.
type rewrite struct {
	taken, brought map[string]int
	own            bool
}

// commentCount counts the comment lines of text, which root was read from, with those
// that have only a dash before them.
func commentCount(text string, root *yaml.Node) map[string]int {
	count := map[string]int{}
	lines := strings.Split(text, "\n")
	for i, is := range commentLines(lines, root) {
		if is {
			count[strings.TrimSpace(lines[i])]++
		} else if text := afterDash(lines[i]); text != "" {
			count[text]++
		}
	}
	return count
}

// commentsOf is commentCount of a text that is not read yet, nil when it cannot be.
func commentsOf(text string) map[string]int {
	var read yaml.Node
	if yaml.Unmarshal([]byte(text), &read) != nil {
		return nil
	}
	return commentCount(text, &read)
}

// ownComments takes out of step, a copy of the step at index of the config text that doc
// was read from, the comment lines that are tied to it but belong to the text around it.
func ownComments(step *yaml.Node, text string, doc *yaml.Node, index int) {
	lines := strings.Split(text, "\n")
	s := &splicer{lines: lines}
	s.findComments(doc)
	root, was := doc.Content[0], stepsOf(doc.Content[0])[index]
	top, ok := s.layoutOf(root, 0, len(lines), false)
	for i := 0; ok && i < len(top.lines); i++ {
		list := root.Content[2*i+1]
		if list.Kind != yaml.SequenceNode || index >= len(list.Content) || list.Content[index] != was {
			continue
		}
		if l, ok := s.layoutOf(list, top.lines[i]+1, top.starts[i+1], false); ok {
			own := map[string]int{afterDash(lines[l.lines[index]]): 1}
			for at := l.starts[index]; at < s.tailStart(l.lines[index], l.starts[index+1], anyColumn); at++ {
				if s.comment[at] {
					own[strings.TrimSpace(lines[at])]++
				}
			}
			s.trim(step, nil, own, 0)
		}
	}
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
func splice(text string, was, t *yaml.Node, orig map[*yaml.Node]*yaml.Node, rewritten map[*yaml.Node]*rewrite) (out string, ok bool) {
	if len(was.Content) != 1 || len(t.Content) != 1 {
		return "", false
	}
	s := &splicer{
		lines:     strings.Split(strings.TrimSuffix(text, "\n"), "\n"),
		orig:      orig,
		rewritten: rewritten,
		indent:    indentOf(was),
		memo:      map[*yaml.Node]bool{},
	}
	s.findComments(was)
	if s.sameAs(t) {
		return text, true
	}
	p, root := was.Content[0], t.Content[0]
	if root.Kind != yaml.MappingNode || orig[root] != p {
		return "", false
	}
	lines, ok := s.patchMapping(p, root, 0, len(s.lines), false)
	if !ok && (len(p.Content) == 0 && s.onlyComments() || len(root.Content) == 0) {
		// The comments of a file with no setting in it stay above the first one, and
		// those of one that lost its last setting stay.
		var written []string
		written, ok = s.renderNew(root, 0)
		lines = s.text(s.staying(p, root, 0, 0, len(s.lines), false))
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, written...)
	}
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

func columnOf(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }

// commentLines tells which of the lines, that root was read from, are comments: those
// that start with a # and are not of a text that goes on over lines.
func commentLines(lines []string, root *yaml.Node) []bool {
	out := make([]bool, len(lines))
	for i, l := range lines {
		out[i] = strings.HasPrefix(strings.TrimSpace(l), "#")
	}
	place := columnsOf(lines)
	var walk func(n *yaml.Node, column int)
	walk = func(n *yaml.Node, column int) {
		if n.Kind == yaml.ScalarNode && n.Line > 0 {
			for i := n.Line; i < min(textEnd(lines, n, column, place), len(lines)); i++ {
				out[i] = false
			}
		}
		for i, child := range n.Content {
			switch {
			case n.Kind == yaml.MappingNode && i%2 == 1:
				walk(child, n.Content[i-1].Column-1)
			case n.Kind == yaml.SequenceNode && n.Style&yaml.FlowStyle == 0:
				walk(child, n.Column-1)
			default:
				walk(child, column)
			}
		}
	}
	walk(root, -1)
	return out
}

// columnsOf gives where in a line a column is, which counts characters. The texts of
// a line are asked for one after the other, so the last line is kept.
func columnsOf(lines []string) func(line, column int) int {
	last, starts := -1, []int(nil)
	return func(line, column int) int {
		if line != last {
			last, starts = line, starts[:0]
			for i := range lines[line] {
				starts = append(starts, i)
			}
		}
		if column >= len(starts) {
			return len(lines[line])
		}
		return starts[column]
	}
}

// blockHeader is what a block text starts with, with the indent it can give.
var blockHeader = regexp.MustCompile(`[|>][+-]?([1-9]?)[+-]?\s*(#.*)?$`)

var dashComment = regexp.MustCompile(`^\s*-\s+(#.*)$`)

// afterDash is the comment of a line that has a list dash and nothing else but it.
func afterDash(line string) string {
	if c := dashComment.FindStringSubmatch(line); c != nil {
		return strings.TrimSpace(c[1])
	}
	return ""
}

// findComments sets comment and last for the lines, which root was read from.
func (s *splicer) findComments(root *yaml.Node) {
	s.comment, s.last = commentLines(s.lines, root), map[string]int{}
	for i, is := range s.comment {
		if is {
			s.last[strings.TrimSpace(s.lines[i])] = i
		} else if text := afterDash(s.lines[i]); text != "" {
			s.last[text] = i
		}
	}
}

// textEnd is the line after the last one of the text n, which is in an entry that
// starts at column. place is columnsOf the lines.
func textEnd(lines []string, n *yaml.Node, column int, place func(line, column int) int) int {
	at := n.Line - 1
	switch {
	case n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0:
		indent := 0
		if header := blockHeader.FindStringSubmatch(lines[at]); header != nil && header[1] != "" {
			indent = max(column, 0) + int(header[1][0]-'0')
		}
		for at++; at < len(lines); at++ {
			if blankLine(lines[at]) {
				continue
			}
			if indent == 0 {
				indent = max(columnOf(lines[at]), column+1)
			}
			if columnOf(lines[at]) < indent {
				break
			}
		}
		return at
	case n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0:
		quote := byte('"')
		if n.Style&yaml.SingleQuotedStyle != 0 {
			quote = '\''
		}
		from := place(at, n.Column-1)
		open := strings.IndexByte(lines[at][from:], quote)
		if open < 0 {
			return at + 1
		}
		rest := lines[at][from+open+1:]
		for {
			for i := 0; i < len(rest); i++ {
				switch {
				case rest[i] == '\\' && quote == '"':
					i++
				case rest[i] != quote:
				case quote == '\'' && i+1 < len(rest) && rest[i+1] == quote:
					i++
				default:
					return at + 1
				}
			}
			if at++; at >= len(lines) {
				return at
			}
			rest = lines[at]
		}
	}
	return at + 1
}

// onlyComments tells whether the text has nothing in it but comments.
func (s *splicer) onlyComments() bool {
	for i, l := range s.lines {
		if !s.comment[i] && !blankLine(l) && l != "---" {
			return false
		}
	}
	return true
}

// commentStart is where the comment lines of the entry at line begin, which starts at
// column: those directly above it, at its column, and not above floor.
func (s *splicer) commentStart(line, floor, column int) int {
	for line > floor && s.comment[line-1] && columnOf(s.lines[line-1]) == column {
		line--
	}
	return line
}

const anyColumn = math.MaxInt

// tailStart is where the comments and blank lines after the last line of an entry
// begin, in the lines up to end, of comments those at column or further out. The entry
// starts at line.
func (s *splicer) tailStart(line, end, column int) int {
	for end > line+1 && (blankLine(s.lines[end-1]) || s.comment[end-1] && columnOf(s.lines[end-1]) <= column) {
		end--
	}
	return end
}

// staying is the comment lines in [lo, hi), the text of p, that stay when it is
// written as t: all but those of the entries that t has no longer, and those a
// request took out.
//
// p itself starts at body; inline is as for layoutOf.
func (s *splicer) staying(p, t *yaml.Node, lo, body, hi int, inline bool) []int {
	gone := make([]bool, hi-lo)
	s.markGone(p, t, body, hi, inline, func(from, to int) {
		for i := from; i < to; i++ {
			gone[i-lo] = true
		}
	})
	taken, _, _ := s.requested(t)
	var stay []int
	for i := lo; i < hi; i++ {
		if !s.comment[i] || gone[i-lo] {
			continue
		}
		if text := strings.TrimSpace(s.lines[i]); taken[text] > 0 {
			taken[text]--
		} else {
			stay = append(stay, i)
		}
	}
	return stay
}

// requested adds up what the request did to the comment lines in n. own is those of
// the nodes in it that are not in the text.
func (s *splicer) requested(n *yaml.Node) (taken, brought, own map[string]int) {
	taken, brought, own = map[string]int{}, map[string]int{}, map[string]int{}
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if r := s.rewritten[n]; r != nil {
			if r.own {
				eachComment(n, func(comment *string, ofLine bool) {
					for l := range strings.SplitSeq(*comment, "\n") {
						if l = strings.TrimSpace(l); l != "" && !ofLine {
							own[l]++
						}
					}
				})
				return
			}
			for text, times := range r.taken {
				taken[text] += times
			}
			for text, times := range r.brought {
				brought[text] += times
			}
		}
		for _, child := range n.Content {
			walk(child)
		}
	}
	walk(n)
	return taken, brought, own
}

// prune is n with no more of each comment line of the file than wanted says. The
// others are of what stands beside n, and are written there. The ones to leave out are
// the first of n, or its last where the file has the line at below or further down.
func (s *splicer) prune(n *yaml.Node, wanted map[string]int, below int) *yaml.Node {
	copies := map[*yaml.Node]*yaml.Node{}
	n = pristine(n, copies)
	own := map[*yaml.Node]bool{}
	for node, r := range s.rewritten {
		own[copies[node]] = r != nil && r.own
	}
	s.trim(n, own, wanted, below)
	return n
}

// trim is prune in place. The comments of the nodes in own all stay.
func (s *splicer) trim(n *yaml.Node, own map[*yaml.Node]bool, wanted map[string]int, below int) {
	comments := func(visit func(text string) (keep bool)) {
		eachCommentBut(own, n, func(comment *string, ofLine bool) {
			if *comment == "" || ofLine {
				return
			}
			var kept []string
			lines := strings.Split(*comment, "\n")
			for _, l := range lines {
				switch text := strings.TrimSpace(l); {
				case text == "" && (len(kept) == 0 || kept[len(kept)-1] == ""):
				case text == "" || visit(text):
					kept = append(kept, strings.TrimRight(l, " \t"))
				}
			}
			if len(kept) < len(lines) {
				*comment = strings.Trim(strings.Join(kept, "\n"), "\n")
			}
		})
	}
	all, seen := map[string]int{}, map[string]int{}
	comments(func(text string) bool { all[text]++; return true })
	comments(func(text string) bool {
		seen[text]++
		switch at, in := s.last[text]; {
		case !in:
			return true
		case at >= below:
			return seen[text] <= wanted[text]
		}
		return seen[text] > all[text]-wanted[text]
	})
}

// renderNew is render for an entry that the text does not have.
func (s *splicer) renderNew(n *yaml.Node, column int) ([]string, bool) {
	_, brought, _ := s.requested(n)
	return s.render(s.prune(n, brought, len(s.lines)), column)
}

// markGone calls gone with the lines of each entry of p that t has no longer.
func (s *splicer) markGone(p, t *yaml.Node, lo, hi int, inline bool, gone func(from, to int)) {
	if _, whole := s.rewritten[t]; whole || s.orig[t] != p || p.Kind != t.Kind {
		return
	}
	left := map[*yaml.Node]*yaml.Node{}
	for _, child := range t.Content {
		if was := s.orig[child]; was != nil {
			left[was] = child
		}
	}
	l, ok := s.layoutOf(p, lo, hi, inline)
	if !ok {
		return
	}
	for i, line := range l.lines {
		entry, value := p.Content[i*l.each], p.Content[(i+1)*l.each-1]
		if left[entry] == nil {
			gone(l.starts[i], s.tailStart(line, l.starts[i+1], anyColumn))
			continue
		}
		if now := left[value]; now != nil {
			onLine := value.Line-1 == line
			from := line
			if !onLine {
				from++
			}
			s.markGone(value, now, from, l.starts[i+1], onLine, gone)
		}
	}
}

// layout is where the entries of a block mapping or list stand in the text.
type layout struct {
	// column is where the keys or the dashes are.
	column int
	// lines is where each entry has its key or dash, and starts where its text
	// begins, with its comments; the last start is where the text of all ends.
	lines, starts []int
	// lo is the first line of the text of all of them.
	lo int
	// each is how many nodes an entry has: a key and a value, or an item.
	each int
}

// layoutOf is where the entries of p are in the lines [lo, hi), which are its text.
// inline is set when the first key of a mapping is on the line of a list dash. ok is
// false when p is not a block of which each entry starts a line.
func (s *splicer) layoutOf(p *yaml.Node, lo, hi int, inline bool) (l layout, ok bool) {
	if len(p.Content) == 0 || p.Style&yaml.FlowStyle != 0 {
		return l, false
	}
	switch p.Kind {
	case yaml.MappingNode:
		l.each, l.column = 2, p.Content[0].Column-1
		for i := 0; i < len(p.Content); i += 2 {
			if p.Content[i].Column-1 != l.column {
				return l, false
			}
			l.lines = append(l.lines, p.Content[i].Line-1)
		}
	case yaml.SequenceNode:
		l.each, l.column = 1, -1
		for _, item := range p.Content {
			line, col := item.Line-1, item.Column-1
			if line < lo || line >= hi || col > len(s.lines[line]) {
				return l, false
			}
			before := s.lines[line][:col]
			if blankLine(before) {
				// The dash is further up, with nothing after it but a comment.
				for line--; line > lo && (s.comment[line] || blankLine(s.lines[line])); {
					line--
				}
				if line < lo {
					return l, false
				}
				before, _, _ = strings.Cut(s.lines[line], "#")
			}
			dash := strings.Index(before, "-")
			if strings.TrimSpace(before) != "-" || (l.column >= 0 && dash != l.column) {
				return l, false
			}
			l.column = dash
			l.lines = append(l.lines, line)
		}
	default:
		return l, false
	}
	prev := lo - 1
	for i, line := range l.lines {
		if line <= prev || line >= hi {
			return l, false
		}
		start := lo
		if i > 0 || !inline {
			start = line
			// A merge is never taken away, only written out, so what is said above it stays.
			if p.Kind != yaml.MappingNode || !isMerge(p.Content[i*l.each]) {
				start = s.commentStart(line, prev+1, l.column)
			}
		} else if line != lo || len(s.lines[lo]) < l.column {
			return l, false
		}
		l.starts = append(l.starts, start)
		prev = line
	}
	l.lo, l.starts = lo, append(l.starts, hi)
	return l, true
}

// taken is what the entries of p that are taken out of their place leave in the text:
// the lines from tails on, which are not their own. tails is -1 for an entry that
// stays. What the first entries leave goes to the end of the preamble, the rest to the
// entry before it that stays.
func (s *splicer) taken(l layout, tails []int, preamble []string) (before []string, after []piece) {
	after = make([]piece, len(l.lines))
	to := -1
	for i, start := range tails {
		if start < 0 {
			to = i
			continue
		}
		tail, blank := trimBlank(s.lines[start:l.starts[i+1]])
		switch {
		case len(tail) == 0:
			continue
		case to < 0 && len(preamble) == 0:
			for blankLine(tail[0]) {
				tail = tail[1:]
			}
			fallthrough
		case to < 0:
			preamble = append(append(slices.Clip(preamble), tail...), slices.Repeat([]string{""}, blank)...)
		default:
			after[to].lines, after[to].blank = append(after[to].lines, tail...), blank
		}
	}
	return preamble, after
}

// text is the lines at the places given.
func (s *splicer) text(at []int) []string {
	lines := make([]string, len(at))
	for i, line := range at {
		lines[i] = s.lines[line]
	}
	return lines
}

// hasBlock finds a text written as a block, whose lines go on as long as they are
// further in.
var hasBlock = regexp.MustCompile(`(?m)(^|[\s:-])[|>][-+0-9]*$`)

// under is the comment lines to write under those of an entry at column. In an entry
// with a block text they are moved out to it, or they would be read as of the text.
func under(entry, comments []string, column int) []string {
	if !hasBlock.MatchString(strings.Join(entry, "\n")) {
		return comments
	}
	out := make([]string, len(comments))
	for i, l := range comments {
		if out[i] = l; columnOf(l) > column {
			out[i] = spaces(column) + strings.TrimSpace(l)
		}
	}
	return out
}

// renderOver is render for an entry that is written anew over the lines [start, end),
// where it is at line and column. The comment lines that stay are written too: where
// the encoder did not write them, those above the entry are above it, those in it after
// its first line, those at its end there, and those after it as they were.
func (s *splicer) renderOver(n *yaml.Node, stay []int, start, line, end, column int) ([]string, bool) {
	tail := s.tailStart(line, end, column)
	stays := map[int]bool{}
	_, wanted, own := s.requested(n)
	for _, at := range stay {
		stays[at] = true
		if at < tail {
			wanted[strings.TrimSpace(s.lines[at])]++
		}
	}
	if text := afterDash(s.lines[line]); text != "" {
		wanted[text]++
	}
	lines, ok := s.render(s.prune(n, wanted, tail), column)
	if !ok {
		return nil, false
	}
	// An entry with an alias cannot be read on its own; then each # is taken for a comment.
	var read yaml.Node
	text := strings.Join(lines, "\n")
	_ = yaml.Unmarshal([]byte(text), &read)
	written := commentCount(text, &read)
	for text, times := range own {
		written[text] -= times
	}
	var out, inside, last []string
	lastLine := s.tailStart(line, end, anyColumn)
	for _, at := range stay {
		switch text := strings.TrimSpace(s.lines[at]); {
		case at >= tail:
		case written[text] > 0:
			written[text]--
		case at < line:
			out = append(out, s.lines[at])
		case at < lastLine:
			inside = append(inside, s.lines[at])
		default:
			last = append(last, s.lines[at])
		}
	}
	if at := secondLine(lines, &read); at > 0 && len(inside) > 0 {
		if columnOf(inside[len(inside)-1]) == columnOf(lines[at]) {
			// They are not of the entry below them.
			inside = append(inside, "")
		}
		lines = slices.Insert(lines, at, inside...)
	} else {
		last = append(inside, last...)
	}
	out = append(append(out, lines...), under(lines, last, column)...)
	for at := tail; at < end; at++ {
		if blankLine(s.lines[at]) || stays[at] {
			out = append(out, s.lines[at])
		}
	}
	return out, true
}

// secondLine is the line after the first of the entry in lines, which root was read from.
// 0 when a comment cannot stand there, as in a text of several lines.
func secondLine(lines []string, root *yaml.Node) int {
	starts := make([]bool, len(lines))
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind != yaml.DocumentNode && n.Line > 0 && n.Line <= len(lines) {
			starts[n.Line-1] = true
		}
		for _, child := range n.Content {
			walk(child)
		}
	}
	walk(root)
	first := slices.Index(starts, true)
	next := first + 1
	for next < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[next]), "#") {
		next++
	}
	if first < 0 || next == len(lines) || !starts[next] {
		return 0
	}
	return first + 1
}

// piece is the text of one entry of a mapping or one item of a list.
type piece struct {
	lines []string
	// blank is the blank lines the entry ended with where it was; fresh is set
	// for an entry the edit made or moved.
	blank int
	fresh bool
	// last is set for the entry that was the last one.
	last bool
	// joined is set for an entry that comes after what it came after in the file.
	joined bool
}

func trimBlank(lines []string) (kept []string, blank int) {
	kept = lines
	for len(kept) > 0 && blankLine(kept[len(kept)-1]) {
		kept = kept[:len(kept)-1]
		blank++
	}
	return kept, blank
}

// assemble writes the pieces, which are entries at column, in order. The blank lines
// between entries are those the file had between its entries, and those after the last
// are those it had after its last, wherever an entry has been moved to. A comment that
// did not stand above an entry gets a blank line before it, or it would be that one's.
func assemble(preamble []string, pieces []piece, inter, lastTail, column int) []string {
	out := slices.Clone(preamble)
	for i, p := range pieces {
		if at := len(out) - 1; at >= 0 && !p.joined && strings.HasPrefix(strings.TrimSpace(out[at]), "#") && columnOf(out[at]) == column {
			out = append(out, "")
		}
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

// moved tells which of the entries, given by their places in the file, are not in the
// order of the file: those that are not in the longest run that is. A new one is -1.
func moved(at []int) []bool {
	// ends is where the best run of each length ends, before the one before each in its run.
	var ends []int
	before := make([]int, len(at))
	for k, i := range at {
		if i < 0 {
			continue
		}
		length := sort.Search(len(ends), func(n int) bool { return at[ends[n]] >= i })
		if before[k] = -1; length > 0 {
			before[k] = ends[length-1]
		}
		ends = append(ends[:length], append([]int{k}, ends[min(length+1, len(ends)):]...)...)
	}
	out := make([]bool, len(at))
	for k, i := range at {
		out[k] = i >= 0
	}
	if len(ends) > 0 {
		for k := ends[len(ends)-1]; k >= 0; k = before[k] {
			out[k] = false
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
	out, err := encode(n, s.indent)
	if err != nil {
		return nil, false
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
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
	out, err := encode(&c, 2)
	if err != nil {
		return "", false
	}
	text := strings.TrimSuffix(string(out), "\n")
	if text == "" || strings.Contains(text, "\n") {
		return "", false
	}
	return line[:col] + text + rest[end:], true
}

// patchMapping is the lines [lo, hi) of the text, which are the body of the block
// mapping p, written for t, the edited mapping. inline is set when the first key
// is on the line of a list dash.
func (s *splicer) patchMapping(p, t *yaml.Node, lo, hi int, inline bool) ([]string, bool) {
	if len(t.Content) == 0 || t.Style&yaml.FlowStyle != 0 || t.Kind != yaml.MappingNode {
		return nil, false
	}
	l, ok := s.layoutOf(p, lo, hi, inline)
	if !ok {
		return nil, false
	}
	K := l.column
	prefix := ""
	if inline {
		prefix = s.lines[lo][:K]
	}
	region := func(i, end int) []string {
		r := slices.Clone(s.lines[l.starts[i]:end])
		if i == 0 && inline {
			r[0] = spaces(K) + r[0][K:]
		}
		return r
	}
	return s.assembleAll(p, t, l, prefix, func(i, j, end int) ([]string, bool) {
		if i < 0 {
			return s.renderNew(&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: t.Content[j : j+2]}, K)
		}
		return s.patchEntry(p, i, t.Content[j], t.Content[j+1], region(i, end), l.starts[i], end, K)
	})
}

// assembleAll puts the entries of t together, those that p has where p has them.
// write is the lines of the entry at j in t, which is entry i of p with its text up to
// end, or new when i is -1. prefix is what is before the first entry on its line.
func (s *splicer) assembleAll(p, t *yaml.Node, l layout, prefix string, write func(i, j, end int) ([]string, bool)) ([]string, bool) {
	n := len(l.lines)
	index := map[*yaml.Node]int{}
	whole := make([]piece, n)
	tails := make([]int, n)
	for i := range n {
		kept, blank := trimBlank(s.lines[l.starts[i]:l.starts[i+1]])
		whole[i] = piece{lines: kept, blank: blank, last: i == n-1}
		index[p.Content[i*l.each]] = i
		tails[i] = s.tailStart(l.lines[i], l.starts[i+1], anyColumn)
	}
	inter, lastTail := spacing(whole)
	at := make([]int, 0, len(t.Content)/l.each)
	for j := 0; j < len(t.Content); j += l.each {
		i := -1
		if was := s.orig[t.Content[j]]; was != nil {
			if k, found := index[was]; found {
				i = k
			}
		}
		at = append(at, i)
	}
	// An entry that was moved leaves the comments after it where they are, as one that
	// is taken away does, but for those further in than it.
	moves := moved(at)
	for k, i := range at {
		if i >= 0 {
			if tails[i] = -1; moves[k] {
				tails[i] = s.tailStart(l.lines[i], l.starts[i+1], l.column)
			}
		}
	}
	preamble, after := s.taken(l, tails, s.lines[l.lo:l.starts[0]])
	if prefix != "" && len(preamble) > 0 {
		// There is no room for a comment between the dash and the first key.
		return nil, false
	}
	var pieces []piece
	for k, i := range at {
		end := 0
		if i >= 0 {
			if end = l.starts[i+1]; moves[k] {
				end = tails[i]
			}
		}
		lines, ok := write(i, k*l.each, end)
		if !ok {
			return nil, false
		}
		if i < 0 || moves[k] {
			pieces = append(pieces, piece{lines: lines, fresh: true})
			continue
		}
		next := piece{lines: lines, blank: whole[i].blank, last: i == n-1, joined: k == 0 && i == 0}
		if k > 0 && at[k-1] == i-1 && i > 0 && !moves[k-1] {
			was, now := whole[i-1].lines, pieces[k-1].lines
			now, _ = trimBlank(now)
			next.joined = now[len(now)-1] == was[len(was)-1]
		}
		if len(after[i].lines) > 0 {
			body, blank := trimBlank(lines)
			next.lines = append(slices.Concat(body, slices.Repeat([]string{""}, blank)), under(body, after[i].lines, l.column)...)
			next.blank = after[i].blank
		}
		pieces = append(pieces, next)
	}
	out := assemble(preamble, pieces, inter, lastTail, l.column)
	if prefix != "" {
		if len(out[0]) < len(prefix) {
			return nil, false
		}
		out[0] = prefix + out[0][len(prefix):]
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
		line := pk.Line - 1
		stay := s.staying(pv, tv, start, line+1, end, false)
		return s.renderOver(&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{tk, tv}}, stay, start, line, end, K)
	}
	keyAt := pk.Line - 1 - start
	if _, whole := s.rewritten[tv]; whole || !s.sameAs(tk) || s.orig[tv] != pv || keyAt < 0 || keyAt >= len(r) || pv.Kind != tv.Kind {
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
	if len(t.Content) == 0 || t.Style&yaml.FlowStyle != 0 || t.Kind != yaml.SequenceNode {
		return nil, false
	}
	l, ok := s.layoutOf(p, lo, hi, false)
	if !ok {
		return nil, false
	}
	return s.assembleAll(p, t, l, "", func(i, j, end int) ([]string, bool) {
		if i < 0 {
			return s.renderNew(&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: t.Content[j : j+1]}, l.column)
		}
		start := l.starts[i]
		return s.patchItem(p.Content[i], t.Content[j], slices.Clone(s.lines[start:end]), start, l.lines[i], end, l.column)
	})
}

// patchItem is the lines of a list item that was pi and is now ti.
func (s *splicer) patchItem(pi, ti *yaml.Node, r []string, start, dash, end, D int) ([]string, bool) {
	if s.sameAs(ti) {
		return r, true
	}
	// The item may start on a line after its dash.
	at, onLine := pi.Line-1, pi.Line-1 == dash
	body := dash
	if !onLine {
		body++
	}
	fresh := func() ([]string, bool) {
		stay := s.staying(pi, ti, start, body, end, onLine)
		return s.renderOver(&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{ti}}, stay, start, dash, end, D)
	}
	if _, whole := s.rewritten[ti]; whole || pi.Kind != ti.Kind {
		return fresh()
	}
	switch pi.Kind {
	case yaml.ScalarNode:
		if line, ok := s.token(r[at-start], pi.Column-1, pi, ti); ok {
			r[at-start] = line
			return r, true
		}
	case yaml.MappingNode:
		if pi.Style&yaml.FlowStyle == 0 && ti.Style&yaml.FlowStyle == 0 && ti.Anchor == pi.Anchor && ti.Tag == pi.Tag &&
			ti.HeadComment == pi.HeadComment && ti.LineComment == pi.LineComment && ti.FootComment == pi.FootComment {
			if inner, ok := s.patchMapping(pi, ti, body, end, onLine); ok {
				return append(slices.Clone(r[:body-start]), inner...), true
			}
		}
	}
	return fresh()
}
