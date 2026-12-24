package config

import (
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// writtenSteps is a config text with where its steps are in it.
type writtenSteps struct {
	*splicer
	list *yaml.Node
	at   layout
}

// stepsIn finds the steps in text, which doc was read from. nil when the text has no list
// of them in which each starts a line.
func stepsIn(text string, doc *yaml.Node, rewritten map[*yaml.Node]*rewrite) *writtenSteps {
	if len(doc.Content) == 0 {
		return nil
	}
	root := doc.Content[0]
	list := descend(root, []any{"Steps"})
	s := newSplicer(text, doc, map[*yaml.Node]*yaml.Node{}, rewritten)
	top, ok := s.layoutOf(root, 0, len(s.lines), false)
	for i := 0; ok && list != nil && i < len(top.lines); i++ {
		if root.Content[2*i+1] != list {
			continue
		}
		if at, ok := s.layoutOf(list, top.lines[i]+1, top.starts[i+1], false); ok && list.Kind == yaml.SequenceNode {
			return &writtenSteps{s, list, at}
		}
	}
	return nil
}

// onlyOwnComments takes out of each step in root, which data was read as, the comments
// that the library ties to it and that are not in its lines.
func onlyOwnComments(root *yaml.Node, data []byte) {
	document, _, err := parseDocument(data)
	if err != nil {
		return
	}
	in := stepsIn(plainEnds(string(data)), &document, nil)
	if in == nil {
		return
	}
	for i, step := range stepsOf(root) {
		in.ownComments(step, i, nil)
	}
}

// tail is the line after the last of step i.
func (w *writtenSteps) tail(i int) int {
	return w.tailStart(w.at.lines[i], w.at.starts[i+1], w.at.column)
}

// comments counts the comment lines of step i, with what a request did to them.
func (w *writtenSteps) comments(i int, change *rewrite) map[string]int {
	count := map[string]int{}
	for line := w.at.starts[i]; line < w.tail(i); line++ {
		if text := w.commentAt(line); text != "" {
			count[text]++
		}
	}
	if change != nil {
		for text, times := range change.brought {
			count[text] += times
		}
		for text, times := range change.taken {
			count[text] -= times
		}
	}
	return count
}

// ownComments leaves in n, which is step i as the library reads it with what a request did
// to it, only the comments that are in its lines.
func (w *writtenSteps) ownComments(n *yaml.Node, i int, change *rewrite) {
	wanted, was := w.comments(i, change), w.list.Content[i]
	if change != nil || n.Kind != yaml.MappingNode || len(n.Content) == 0 || was.Kind != n.Kind {
		w.trim(n, wanted, 0)
		return
	}
	// What is above its first key can be the same as what is further up.
	var above []string
	for line := w.at.starts[i]; line < was.Line-1; line++ {
		if text := w.commentAt(line); text != "" {
			above = append(above, text)
			wanted[text]--
		}
	}
	n.HeadComment, n.Content[0].HeadComment = "", ""
	w.trim(n, wanted, 0)
	n.HeadComment = strings.Join(above, "\n")
}

// after is the gap after step i. The one before the first step is after step -1.
func (w *writtenSteps) after(i int) []string {
	if i < 0 {
		return w.lines[w.at.lo:w.at.starts[0]]
	}
	return w.gap(w.at, i)
}

// gapComments is the comments in the gaps after step from and on to the one before step to.
func (w *writtenSteps) gapComments(from, to int) (said []string) {
	for i := from; i < to; i++ {
		said = append(said, commentsOfGap(w.after(i))...)
	}
	return said
}

func commentsOfGap(gap []string) (said []string) {
	for _, line := range gap {
		if !blankLine(line) {
			said = append(said, strings.TrimSpace(line))
		}
	}
	return said
}

// gapsBack gives the steps in out, which are all of the running config in their order, the
// gaps they have there: an edit writes nothing in a gap, but can leave a comment of one in
// another. When a step is not yet what it was and a comment is there that is of no gap, as
// one that outlived what stood after it in the step, all gaps stay as they are.
func (w *writtenSteps) gapsBack(out []entry, column int) {
	if column != w.at.column {
		return
	}
	same, now := true, []string(nil)
	for k, e := range out {
		same = same && (k == 0 || slices.Equal(e.lines, w.lines[w.at.starts[k-1]:w.tail(k-1)]))
		now = append(now, commentsOfGap(e.gap)...)
	}
	running := w.gapComments(-1, len(out)-1)
	slices.Sort(now)
	slices.Sort(running)
	if !same && !slices.Equal(now, running) {
		return
	}
	for k := range out {
		// More or fewer blank lines after the last step can be those of another setting now.
		if gap := w.after(k - 1); k < len(out)-1 || len(gap) == len(out[k].gap) || !slices.Equal(commentsOfGap(gap), commentsOfGap(out[k].gap)) {
			out[k].gap = gap
		}
	}
}

// stepEdits is what a request did to whole steps and items.
type stepEdits struct {
	// back is the steps that are put back as the running config has them.
	back map[*yaml.Node]*putBack
	// lifted is the steps and items that were moved.
	lifted map[*yaml.Node]bool
	// ids is the ids of the steps in the text, before the request.
	ids []string
	// running is the running config, nil when its steps do not each start a line.
	running *writtenSteps
	// whole says that the draft has its steps after a step was put back: all of them, in
	// their order, and no other.
	whole bool
}

// putBack is a step that is put back as the running config has it.
type putBack struct {
	// in is the running config, and index the step's place in it.
	in    *writtenSteps
	index int
	// over is the step of the draft it takes the place of, nil when there is none.
	over *yaml.Node
	// prev is the running step that it stands after in the draft, -1 when it is the first.
	prev int
	// outlived counts the comments of it that the gaps of the draft have, which it brings.
	outlived map[string]int
}

// findOutlived sets outlived for the steps in back. No edit takes a comment out of a gap, so
// one that the gaps in draft have more often than those of the running config outlived what
// stood after it in a step, which does not have it now. When another step has lost the same
// one, it is not known which of them left it, and it stays: better once more than gone.
func (s *splicer) findOutlived(draft *writtenSteps, back []*putBack) {
	if len(back) == 0 {
		return
	}
	spare := map[string]int{}
	for _, text := range draft.gapComments(-1, len(draft.at.lines)) {
		spare[text]++
	}
	for _, text := range s.running.gapComments(-1, len(s.running.at.lines)) {
		spare[text]--
	}
	lost := func(k int) map[string]int {
		count := s.running.comments(k, nil)
		if i := slices.Index(s.ids, runningStepID(k)); i >= 0 {
			for text, times := range draft.comments(i, nil) {
				count[text] = max(count[text]-times, 0)
			}
		}
		return count
	}
	for k := range s.running.at.lines {
		if !slices.ContainsFunc(back, func(b *putBack) bool { return b.index == k }) {
			for text, times := range lost(k) {
				spare[text] -= times
			}
		}
	}
	for _, b := range back {
		b.outlived = lost(b.index)
		for text, times := range b.outlived {
			b.outlived[text] = max(min(times, spare[text]), 0)
			spare[text] -= b.outlived[text]
		}
	}
}

// withoutOutlived is gap without the comments of b that are in it.
func (b *putBack) withoutOutlived(gap []string) []string {
	var out []string
	for i, line := range gap {
		if text := strings.TrimSpace(line); b.outlived[text] > 0 {
			b.outlived[text]--
			// The empty lines around it are one gap now.
			if i+1 < len(gap) && blankLine(gap[i+1]) {
				out = trimBlank(out)
			}
			continue
		}
		out = append(out, line)
	}
	return out
}

// text is the lines of step, which is the one that is put back with what the request
// changed in it after that, for a list with its dashes at column.
func (b *putBack) text(step *yaml.Node, column int) ([]string, bool) {
	at, start, end := b.in.at, b.in.at.starts[b.index], b.in.tail(b.index)
	lines, ok := b.in.patchItem(b.in.list.Content[b.index], step, slices.Clone(b.in.lines[start:end]), start, at.lines[b.index], end, at.column)
	if column != at.column {
		for i, line := range lines {
			if !blankLine(line) {
				lines[i] = spaces(max(columnOf(line)+column-at.column, 0)) + strings.TrimLeft(line, " ")
			}
		}
	}
	return lines, ok
}

// gaps parts the gap of the draft that the step is put into, which is after running step
// prev, so that each comment is on the side of the step where the running config has it.
// One that outlived what stood after it in the step comes back with the step. first and
// last say that no step is before the gap or after it; blank lines that the running
// config cannot tell are as many as between.
func (b *putBack) gaps(gap []string, prev int, first, last bool, between int) (before, after []string) {
	var at []int
	var said []string
	for i, line := range gap {
		if !blankLine(line) {
			at, said = append(at, i), append(said, strings.TrimSpace(line))
		}
	}
	above, running := 0, b.in.gapComments(prev, b.index)
	for above < min(len(said), len(running)) && said[above] == running[above] {
		above++
	}
	rest := above
	for rest < len(said) && b.outlived[said[rest]] > 0 {
		b.outlived[said[rest]]--
		rest++
	}
	if prev == b.index && rest == 0 {
		return nil, gap
	}
	if above > 0 {
		before = gap[:at[above-1]+1]
	}
	if above > 0 || !first || b.index == 0 {
		before = slices.Concat(before, blanks(trailing(b.in.lines[b.in.at.lo:b.in.at.starts[b.index]])))
	}
	own := b.in.after(b.index)
	blank := 0
	for blank < len(own) && blankLine(own[blank]) {
		blank++
	}
	switch {
	case rest < len(at):
		return before, slices.Concat(blanks(blank), gap[at[rest]:])
	case last:
		blank = trailing(gap)
	case b.index == len(b.in.at.lines)-1:
		blank = between
	}
	return before, blanks(blank)
}

// runningStep is a copy of the running step k for the draft. An alias in it stays one
// when the draft has what it stands for.
func (e *editor) runningStep(k int) (*yaml.Node, error) {
	anchors := map[string]*yaml.Node{}
	var aliases []*yaml.Node
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.AliasNode {
			aliases = append(aliases, n)
		} else if n.Anchor != "" {
			if _, twice := anchors[n.Anchor]; twice {
				n = &yaml.Node{Anchor: n.Anchor, Content: n.Content}
			}
			anchors[n.Anchor] = n
		}
		for _, child := range n.Content {
			walk(child)
		}
	}
	walk(e.doc)
	orig := map[*yaml.Node]*yaml.Node{}
	if e.running != nil {
		orig = e.running.orig
	}
	var copied func(n *yaml.Node) (*yaml.Node, error)
	copied = func(n *yaml.Node) (*yaml.Node, error) {
		c := *n
		if n.Kind == yaml.AliasNode {
			if c.Alias = anchors[n.Value]; !sameExpanded(c.Alias, n.Alias) {
				return e.copyNode(n)
			}
			orig[&c] = n
			return &c, nil
		}
		if e.budget--; e.budget < 0 {
			return nil, e.fail("the config expands to too many values")
		}
		if n.Anchor != "" {
			if _, taken := anchors[n.Anchor]; taken {
				c.Anchor = ""
			} else {
				anchors[n.Anchor] = &c
			}
		}
		e.copied(n, &c)
		orig[&c] = n
		c.Content = make([]*yaml.Node, len(n.Content))
		for i, child := range n.Content {
			var err error
			if c.Content[i], err = copied(child); err != nil {
				return nil, err
			}
		}
		return &c, nil
	}
	step := stepsOf(e.runDoc.Content[0])[k]
	if e.running != nil {
		e.running.ownComments(step, k, nil)
	}
	was, err := copied(step)
	if err != nil {
		return nil, err
	}
	// What was an alias of something in the step it takes the place of is one of the same here.
	for _, alias := range aliases {
		if to := anchors[alias.Value]; to != alias.Alias && sameExpanded(to, alias.Alias) {
			alias.Alias = to
		}
	}
	return was, nil
}

// sameExpanded tells whether a and b have the same values, with what aliases stand for.
func sameExpanded(a, b *yaml.Node) bool {
	if a == nil || b == nil {
		return false
	}
	budget := treeBudget
	x, y := expandAliases(a, &budget, false), expandAliases(b, &budget, false)
	return x != nil && y != nil && sameValues(x, y)
}
