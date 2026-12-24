package config

import (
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
// The lines of an entry are those from its key or dash to the last that is further in
// than that, and the comment lines directly above it at its column. Between two entries
// are the gaps: blank lines, and comments that are of neither. An entry that is taken
// away or moved takes its lines, and a gap stays. The library ties comments to an entry
// by other rules, so of those in the tree only the ones that belong to the entry, or
// that the request brought, are written with it: see prune.
type splicer struct {
	// lines is the text, see textLines.
	lines []string
	// comment is set for the lines that are a comment and nothing else.
	comment []bool
	// last is the last line that each comment is on, alone or after a dash.
	last      map[string]int
	orig      map[*yaml.Node]*yaml.Node
	rewritten map[*yaml.Node]*rewrite
	indent    int
	memo      map[*yaml.Node]bool
	stepEdits
	// steps is the list of steps of the edited tree.
	steps *yaml.Node
}

// rewrite is what a request did to a node whose content it sent as a whole: how often
// it took each comment line out of what it was shown, and brought one in.
type rewrite struct{ taken, brought map[string]int }

// commentCount counts the comments in lines, which root was read from, with those that
// have only a dash before them.
func commentCount(lines []string, root *yaml.Node) map[string]int {
	count := map[string]int{}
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
	return commentCount(textLines(text), &read)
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

func newSplicer(text string, was *yaml.Node, orig map[*yaml.Node]*yaml.Node, rewritten map[*yaml.Node]*rewrite) *splicer {
	s := &splicer{
		lines:     textLines(text),
		orig:      orig,
		rewritten: rewritten,
		indent:    indentOf(was),
		memo:      map[*yaml.Node]bool{},
	}
	s.findComments(was)
	return s
}

// splice is the text of the edited tree t, a document, written over text, from
// which the document was read as was. ok is false when the text cannot be
// followed, in which case the caller writes the tree out whole.
func splice(text string, was, t *yaml.Node, orig map[*yaml.Node]*yaml.Node, rewritten map[*yaml.Node]*rewrite, edits stepEdits) (out string, ok bool) {
	if len(was.Content) != 1 || len(t.Content) != 1 {
		return "", false
	}
	s := newSplicer(text, was, orig, rewritten)
	s.stepEdits, s.steps = edits, descend(t.Content[0], []any{"Steps"})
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
	// The last line has an end if the last one had.
	if last := len(lines) - 1; text != withoutEnd(text) {
		lines = append(lines, "")
	} else if last >= 0 {
		lines[last] = withoutEnd(lines[last])
	}
	return joinLines(lines), true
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
		len(t.Content) == len(p.Content)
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
	for i := range s.lines {
		if text := s.commentAt(i); text != "" {
			s.last[text] = i
		}
	}
}

// commentAt is the comment that is alone on the line, or after a list dash.
func (s *splicer) commentAt(line int) string {
	if s.comment[line] {
		return strings.TrimSpace(s.lines[line])
	}
	return afterDash(s.lines[line])
}

// textEnd is the line after the last one of the text n, which is in an entry that
// starts at column. place is columnsOf the lines.
func textEnd(lines []string, n *yaml.Node, column int, place func(line, column int) int) int {
	at := n.Line - 1
	switch {
	case n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0:
		indent := 0
		if header := blockHeader.FindStringSubmatch(withoutEnd(lines[at])); header != nil && header[1] != "" {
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
		if !s.comment[i] && !blankLine(l) && withoutEnd(l) != "---" {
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

// tailStart is where the gap after an entry at column begins, that starts at line, in the
// lines up to end.
func (s *splicer) tailStart(line, end, column int) int {
	for end > line+1 && (blankLine(s.lines[end-1]) || s.comment[end-1] && columnOf(s.lines[end-1]) <= column) {
		end--
	}
	return end
}

// staying is the comment lines in [lo, hi), the lines of p, that stay when it is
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
	taken, _ := s.requested(t)
	var stay []int
	for i := lo; i < hi; i++ {
		switch text := s.commentAt(i); {
		case text == "" || gone[i-lo]:
		case taken[text] > 0:
			taken[text]--
		default:
			stay = append(stay, i)
		}
	}
	return stay
}

// requested adds up what the request did to the comment lines in n. Those of a step that
// is put back are not in the text, so it brought them.
func (s *splicer) requested(n *yaml.Node) (taken, brought map[string]int) {
	taken, brought = map[string]int{}, map[string]int{}
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if b := s.back[n]; b != nil {
			for text, times := range b.in.comments(b.index, s.rewritten[n]) {
				brought[text] += times
			}
			return
		}
		if r := s.rewritten[n]; r != nil {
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
	return taken, brought
}

// prune is n with no more of each comment line of the file than wanted says. The
// others are of what stands beside n, and are written there. The ones to leave out are
// the first of n, or its last where the file has the line at below or further down.
func (s *splicer) prune(n *yaml.Node, wanted map[string]int, below int) *yaml.Node {
	n = pristine(n, map[*yaml.Node]*yaml.Node{})
	s.trim(n, wanted, below)
	return n
}

// trim is prune in place.
func (s *splicer) trim(n *yaml.Node, wanted map[string]int, below int) {
	comments := func(visit func(text string) (keep bool)) {
		eachComment(n, func(comment *string, ofLine bool) {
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
	_, brought := s.requested(n)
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
			gone(l.starts[i], s.tailStart(line, l.starts[i+1], l.column))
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
var hasBlock = regexp.MustCompile(`(^|[\s:-])[|>][-+0-9]*$`)

// under is the comment lines to write under those of an entry at column. In an entry
// with a block text they are moved out to it, or they would be read as of the text.
func under(entry, comments []string, column int) []string {
	if !slices.ContainsFunc(entry, func(l string) bool { return hasBlock.MatchString(withoutEnd(l)) }) {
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
// its first line, and those at its end there. The gap after it is as it was.
func (s *splicer) renderOver(n *yaml.Node, stay []int, start, line, end, column int) ([]string, bool) {
	tail := s.tailStart(line, end, column)
	_, wanted := s.requested(n)
	for _, at := range stay {
		wanted[s.commentAt(at)]++
	}
	lines, ok := s.render(s.prune(n, wanted, tail), column)
	if !ok {
		return nil, false
	}
	// An entry with an alias cannot be read on its own; then each # is taken for a comment.
	var read yaml.Node
	_ = yaml.Unmarshal([]byte(joinLines(lines)), &read)
	written := commentCount(lines, &read)
	var out, inside, last []string
	lastLine := tail
	for s.comment[lastLine-1] || blankLine(s.lines[lastLine-1]) {
		lastLine--
	}
	for _, at := range stay {
		text := s.commentAt(at)
		said := spaces(columnOf(s.lines[at])) + text
		switch {
		case written[text] > 0:
			written[text]--
		case at <= line:
			out = append(out, said)
		case at < lastLine:
			inside = append(inside, said)
		default:
			last = append(last, said)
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
	return append(out, s.lines[tail:end]...), true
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

func trimBlank(lines []string) []string {
	for len(lines) > 0 && blankLine(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	return lines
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

func spaces(n int) string { return strings.Repeat(" ", n) }

// render writes an entry with the encoder, each line moved right by indent. What is said
// above it stands with no empty line between, or it would not be of the entry.
func (s *splicer) render(n *yaml.Node, indent int) ([]string, bool) {
	out, err := encode(n, s.indent)
	if err != nil {
		return nil, false
	}
	var lines []string
	begun := false
	for _, l := range textLines(string(out)) {
		text := withoutEnd(l)
		if begun = begun || text != "" && text[0] != '#'; text != "" {
			l = spaces(indent) + l
		}
		if text != "" || begun {
			lines = append(lines, l)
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
	rest := withoutEnd(line[col:])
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
	if text == "" || len(textLines(text)) > 1 {
		return "", false
	}
	return line[:col] + text + line[col+end:], true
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

// entry is the lines of an entry and the gap after it.
type entry struct{ lines, gap []string }

// assembleAll puts the entries of t together, those that p has where p has them.
// write is the lines of the entry at j in t, which is entry i of p with its text up to
// end, or new when i is -1. prefix is what is before the first entry on its line.
func (s *splicer) assembleAll(p, t *yaml.Node, l layout, prefix string, write func(i, j, end int) ([]string, bool)) ([]string, bool) {
	n := len(l.lines)
	index := map[*yaml.Node]int{}
	for i := range n {
		index[p.Content[i*l.each]] = i
	}
	at := make([]int, 0, len(t.Content)/l.each)
	for j := 0; j < len(t.Content); j += l.each {
		was := t.Content[j]
		if b := s.back[was]; b != nil {
			was = b.over
		}
		i, found := index[s.orig[was]]
		if !found {
			i = -1
		}
		at = append(at, i)
	}
	moves, stays := moved(at), make([]bool, n)
	if slices.Contains(moves, true) {
		// Of two that changed places, the one that a request moved is the one to move here.
		rest := slices.Clone(at)
		for k := range rest {
			if s.lifted[t.Content[k*l.each]] {
				rest[k] = -1
			}
		}
		moves = moved(rest)
		for k, i := range at {
			moves[k] = moves[k] || i != rest[k]
		}
	}
	for k, i := range at {
		if i >= 0 && !moves[k] {
			stays[i] = true
		}
	}
	var back []*putBack
	for _, entry := range t.Content {
		if b := s.back[entry]; b != nil {
			back = append(back, b)
		}
	}
	s.findOutlived(&writtenSteps{s, p, l}, back)
	between := s.spacing(l)
	// The first one is what is before the entries.
	out, next := []entry{{gap: s.lines[l.lo:l.starts[0]]}}, 0
	// leave goes on to entry i of the file. Those before it leave their gaps.
	leave := func(i int) {
		for ; next < i; next++ {
			last := &out[len(out)-1]
			last.gap = joinGaps(last.gap, s.gap(l, next), next == n-1)
		}
	}
	for k, i := range at {
		j := k * l.each
		b := s.back[t.Content[j]]
		end := 0
		switch {
		case i < 0:
		case moves[k]:
			end = s.tailStart(l.lines[i], l.starts[i+1], l.column)
		default:
			end = l.starts[i+1]
		}
		var lines []string
		ok := false
		if b != nil {
			lines, ok = b.text(t.Content[j], l.column)
		} else {
			lines, ok = write(i, j, end)
		}
		if !ok {
			return nil, false
		}
		switch {
		case i >= 0 && !moves[k]:
			leave(i)
			gap := s.gap(l, i)
			if b != nil {
				_, gap = b.gaps(gap, b.index, false, i == n-1, between)
			} else if at := len(lines) - len(gap); at >= 0 && slices.Equal(lines[at:], gap) {
				lines = lines[:at]
			} else {
				gap = nil
			}
			out, next = append(out, entry{lines, gap}), i+1
		case b != nil:
			for i := next; i < n && !stays[i]; i++ {
				leave(i + 1)
			}
			before, after := b.gaps(out[len(out)-1].gap, b.prev, len(out) == 1, next == n, between)
			out[len(out)-1].gap = before
			out = append(out, entry{lines, after})
		case next < n && !stays[next]:
			// It is in the place of one that goes.
			out, next = append(out, entry{lines, s.gap(l, next)}), next+1
		default:
			gap := blanks(between)
			if last := &out[len(out)-1]; next == n {
				// What is further out than the entries is of what comes after them.
				last.gap, gap = cutGap(last.gap, l.column)
				if len(out) > 1 {
					last.gap = append(slices.Clip(last.gap), blanks(between)...)
				}
			}
			out = append(out, entry{lines, gap})
		}
	}
	leave(n)
	for _, b := range back {
		for k := range out {
			out[k].gap = b.withoutOutlived(out[k].gap)
		}
	}
	if s.whole && s.running != nil && t == s.steps {
		s.running.gapsBack(out, l.column)
	}
	if prefix != "" && len(trimBlank(out[0].gap)) > 0 {
		// There is no room for a comment between the dash and the first key.
		return nil, false
	}
	if prefix != "" {
		out[0].gap = nil
	}
	var text []string
	for k, e := range out {
		// A comment that did not stand above an entry gets a blank line before it, or it
		// would be that one's.
		if last := len(text) - 1; k > 0 && last >= 0 && strings.HasPrefix(strings.TrimSpace(text[last]), "#") && columnOf(text[last]) == l.column {
			if i := at[k-1]; i < 0 || moves[k-1] || l.starts[i] == 0 || s.lines[l.starts[i]-1] != text[last] {
				text = append(text, "")
			}
		}
		text = append(append(text, e.lines...), e.gap...)
	}
	if prefix != "" {
		if len(text[0]) < len(prefix) {
			return nil, false
		}
		text[0] = prefix + text[0][len(prefix):]
	}
	return text, true
}

// gap is the lines between entry i and the one after it that are of neither.
func (s *splicer) gap(l layout, i int) []string {
	return s.lines[s.tailStart(l.lines[i], l.starts[i+1], l.column):l.starts[i+1]]
}

// spacing is the blank lines between the entries, 0 when none has any after it.
func (s *splicer) spacing(l layout) int {
	for i := range len(l.lines) - 1 {
		if blank := trailing(s.gap(l, i)); blank > 0 {
			return blank
		}
	}
	return 0
}

// joinGaps is the gap where an entry between the gaps a and b was. The blank lines are
// those of one of them: of the last gap of all, or of the one with a comment.
func joinGaps(a, b []string, last bool) []string {
	if len(trimBlank(b)) == 0 && !last {
		return a
	}
	return slices.Concat(trimBlank(a), b)
}

// cutGap parts a gap before the first comment that is further out than column.
func cutGap(gap []string, column int) (before, after []string) {
	end := len(gap)
	for i, line := range gap {
		if !blankLine(line) && columnOf(line) < column {
			end = i
			break
		}
	}
	end = len(trimBlank(gap[:end]))
	return gap[:end], gap[end:]
}

func blanks(n int) []string { return make([]string, n) }

// trailing counts the blank lines that lines ends with.
func trailing(lines []string) int { return len(lines) - len(trimBlank(lines)) }

// patchEntry is the lines of entry i of the mapping p, whose key and value are
// now tk and tv. r is its text and starts the line it begins at in the text.
func (s *splicer) patchEntry(p *yaml.Node, i int, tk, tv *yaml.Node, r []string, start, end, K int) ([]string, bool) {
	pk, pv := p.Content[2*i], p.Content[2*i+1]
	if s.sameAs(tk) && s.sameAs(tv) {
		return r, true
	}
	fresh := func() ([]string, bool) {
		line := pk.Line - 1
		stay := s.staying(pv, tv, start, line+1, s.tailStart(line, end, K), false)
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
		if lines, ok := s.patchEmpty(pk, pv, tv, r[:keyAt+1], end, K); ok {
			return lines, true
		}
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

// patchEmpty is patchEntry for a list or a mapping that lost its last entry, which is
// written as [] or {} then, or gets its first. head is the lines down to the key.
func (s *splicer) patchEmpty(pk, pv, tv *yaml.Node, head []string, end, K int) ([]string, bool) {
	line, each, empty := head[len(head)-1], 1, " []"
	if pv.Kind == yaml.MappingNode {
		each, empty = 2, " {}"
	}
	after := pk.Column - 1 + len(pk.Value) + 1
	if pk.Style != 0 || after > len(line) || line[after-1] != ':' || tv.Anchor != "" || pv.Anchor != "" {
		return nil, false
	}
	switch rest := line[after:]; {
	case len(pv.Content) > 0 && (blankLine(rest) || strings.HasPrefix(strings.TrimSpace(rest), "#")) && len(tv.Content) == 0 && pv.Line > pk.Line:
		l, ok := s.layoutOf(pv, pk.Line, end, false)
		if !ok {
			return nil, false
		}
		gap := s.lines[l.lo:l.starts[0]]
		for i := range l.lines {
			gap = joinGaps(gap, s.gap(l, i), i == len(l.lines)-1)
		}
		return slices.Concat(head[:len(head)-1], []string{line[:after] + empty + rest}, gap), true
	case len(pv.Content) == 0 && len(tv.Content) > 0 && tv.Style&yaml.FlowStyle == 0 && strings.HasPrefix(rest, empty):
		l := layout{column: K + s.indent, starts: []int{end}, lo: pk.Line, each: each}
		if s.running != nil && tv == s.steps {
			l.column = s.running.at.column
		}
		inner, ok := s.assembleAll(pv, tv, l, "", func(_, j, _ int) ([]string, bool) {
			return s.renderNew(&yaml.Node{Kind: tv.Kind, Tag: tv.Tag, Content: tv.Content[j : j+each]}, l.column)
		})
		return slices.Concat(head[:len(head)-1], []string{line[:after] + rest[len(empty):]}, inner), ok
	}
	return nil, false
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
		stay := s.staying(pi, ti, start, body, s.tailStart(dash, end, D), onLine)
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
