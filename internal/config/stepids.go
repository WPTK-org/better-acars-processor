package config

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Step states, as the draft says them of each step.
const (
	StepSame    = "same"
	StepChanged = "changed"
	StepMoved   = "moved"
	StepAdded   = "added"
)

// StepEntry is one step of the draft: its id, and the running step it came from.
type StepEntry struct {
	// ID is s<k> for a running step and n<k> for one the draft added.
	ID string
	// RunningID is the running step this one is, empty for an added step.
	RunningID string
	// Moved is set by a move, so that of two steps that swapped places it is the
	// one that was moved which is reported.
	Moved bool
}

// StepTable says which step of the draft is which step of the running config.
// It has one entry for each step of the draft, in the draft's order, and the
// running steps the draft no longer has.
type StepTable struct {
	Steps   []StepEntry
	Deleted []string
	// NextN is the number the next added step is given. It goes on from draft to
	// draft while the program runs, and the program starts it at another number each
	// time: a page that still holds something for a step that is gone never finds its
	// id on another one.
	NextN int
}

// StepView is a step of the draft as the page is told of it.
type StepView struct {
	ID        string  `json:"id"`
	RunningID *string `json:"runningId"`
	State     string  `json:"state"`
}

// NewStepTable is the table of a draft that is the running config: s1 to sn.
// last is the table of the draft before it, nil if there was none.
func NewStepTable(n int, last *StepTable) *StepTable {
	t := &StepTable{NextN: 1}
	if last != nil {
		t.NextN = last.NextN
	}
	for i := range n {
		id := runningStepID(i)
		t.Steps = append(t.Steps, StepEntry{ID: id, RunningID: id})
	}
	return t
}

func runningStepID(i int) string { return "s" + strconv.Itoa(i+1) }

// runningIndex is the position of the running step id names.
func runningIndex(id string) (int, bool) {
	rest, ok := strings.CutPrefix(id, "s")
	n, err := strconv.Atoi(rest)
	return n - 1, ok && err == nil && n >= 1
}

// Clone is a copy that can be changed on its own.
func (t *StepTable) Clone() *StepTable {
	return &StepTable{Steps: slices.Clone(t.Steps), Deleted: slices.Clone(t.Deleted), NextN: t.NextN}
}

// newID is the id of a step that was not there before.
func (t *StepTable) newID() string {
	id := "n" + strconv.Itoa(t.NextN)
	t.NextN++
	return id
}

// insert adds a step the draft made, at i, and returns its id.
func (t *StepTable) insert(i int) string {
	id := t.newID()
	t.Steps = slices.Insert(t.Steps, i, StepEntry{ID: id})
	return id
}

// move takes the step at from and puts it at to.
func (t *StepTable) move(from, to int) {
	entry := t.Steps[from]
	entry.Moved = true
	t.Steps = slices.Insert(slices.Delete(t.Steps, from, from+1), to, entry)
}

// remove drops the step at i. One that was running is listed as deleted.
func (t *StepTable) remove(i int) {
	if id := t.Steps[i].RunningID; id != "" {
		t.Deleted = append(t.Deleted, id)
		t.sortDeleted()
	}
	t.Steps = slices.Delete(t.Steps, i, i+1)
}

func (t *StepTable) sortDeleted() {
	slices.SortFunc(t.Deleted, func(a, b string) int {
		x, _ := runningIndex(a)
		y, _ := runningIndex(b)
		return x - y
	})
}

// indexOf is the position in the draft of the step with this id, or -1.
func (t *StepTable) indexOf(id string) int {
	return slices.IndexFunc(t.Steps, func(e StepEntry) bool { return e.ID == id })
}

// movedSet is the steps whose place differs from the running order. Those
// that keep the order of the running steps they stand among are not moved: the
// longest run of them is kept, and a step that was moved by a move is the one
// to give up its place when it is a tie.
func (t *StepTable) movedSet() map[int]bool {
	type link struct{ at, running int }
	var chain []link
	for i, e := range t.Steps {
		if k, ok := runningIndex(e.RunningID); ok {
			chain = append(chain, link{i, k})
		}
	}
	// best[i] is the weight of the best increasing run that ends at chain[i]: a
	// step that was not moved by a move weighs a little more.
	best := make([]int, len(chain))
	prev := make([]int, len(chain))
	top := -1
	for i, l := range chain {
		weight := 2
		if t.Steps[l.at].Moved {
			weight = 1
		}
		best[i], prev[i] = weight, -1
		for j := range i {
			if chain[j].running < l.running && best[j]+weight > best[i] {
				best[i], prev[i] = best[j]+weight, j
			}
		}
		if top < 0 || best[i] > best[top] {
			top = i
		}
	}
	moved := map[int]bool{}
	for _, l := range chain {
		moved[l.at] = true
	}
	for i := top; i >= 0; i = prev[i] {
		delete(moved, chain[i].at)
	}
	return moved
}

// Views are the steps of the draft with their states. running and draft are the
// step nodes of the two files.
func (t *StepTable) Views(running, draft []*yaml.Node) []StepView {
	moved := t.movedSet()
	out := make([]StepView, len(t.Steps))
	for i, e := range t.Steps {
		v := StepView{ID: e.ID, State: StepAdded}
		if k, ok := runningIndex(e.RunningID); ok && k < len(running) && i < len(draft) {
			id := e.RunningID
			v.RunningID = &id
			switch {
			case canon(running[k]) != canon(draft[i]):
				v.State = StepChanged
			case moved[i]:
				v.State = StepMoved
			default:
				v.State = StepSame
			}
		}
		out[i] = v
	}
	return out
}

// canon is a text that is the same for two nodes that mean the same: comments,
// styles, aliases and the order of keys do not count.
func canon(n *yaml.Node) string {
	var v any
	if n == nil {
		return ""
	}
	if n.Decode(&v) != nil {
		// Two steps that cannot be read are not the same step.
		return fmt.Sprintf("unreadable %p", n)
	}
	if text, err := json.Marshal(v); err == nil {
		return string(text)
	}
	return fmt.Sprint(v)
}

// signature names the modules a step uses, as Filter.Builtin or Send.Webhook.
func signature(step *yaml.Node) string {
	for step != nil && step.Kind == yaml.AliasNode {
		step = step.Alias
	}
	if step == nil || step.Kind != yaml.MappingNode {
		return ""
	}
	var parts []string
	for i := 0; i+1 < len(step.Content); i += 2 {
		block, value := step.Content[i].Value, step.Content[i+1]
		for value.Kind == yaml.AliasNode {
			value = value.Alias
		}
		if value.Kind != yaml.MappingNode {
			parts = append(parts, block)
			continue
		}
		for j := 0; j+1 < len(value.Content); j += 2 {
			parts = append(parts, block+"."+value.Content[j].Value)
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}

// RebuildStepTable works out which draft step is which running step when
// nothing remembers: when the program starts with a draft on disk, or the file
// was changed by hand. Steps that are the same are matched first, then the rest
// by the blocks and modules they use, each in order. was and last are the steps
// and the table of the draft before it, both nil if there was none. When that one
// was a draft of the same running config (sameRun) it says best which step is
// which, so its steps come before the running ones; else only the steps it had
// added count, after them. What is left of the draft is a new step, and what is
// left of the running steps is deleted.
func RebuildStepTable(running, draft, was []*yaml.Node, last *StepTable, sameRun bool) *StepTable {
	t := NewStepTable(0, last)
	t.Steps = make([]StepEntry, len(draft))
	used := map[string]bool{}
	match := func(same func(*yaml.Node) string, old []*yaml.Node, entries []StepEntry) {
		for i, d := range draft {
			if t.Steps[i].ID != "" {
				continue
			}
			text := same(d)
			for k, e := range entries {
				if !used[e.ID] && same(old[k]) == text {
					used[e.ID], t.Steps[i] = true, e
					break
				}
			}
		}
	}
	runs := NewStepTable(len(running), nil).Steps
	switch {
	case last == nil || len(was) != len(last.Steps):
		match(canon, running, runs)
		match(signature, running, runs)
	case sameRun:
		match(canon, was, last.Steps)
		match(canon, running, runs)
		match(signature, was, last.Steps)
		match(signature, running, runs)
	default:
		match(canon, running, runs)
		match(signature, running, runs)
		for _, e := range last.Steps {
			used[e.ID] = used[e.ID] || e.RunningID != ""
		}
		match(canon, was, last.Steps)
		match(signature, was, last.Steps)
	}
	for i := range draft {
		if t.Steps[i].ID == "" {
			t.Steps[i] = StepEntry{ID: t.newID()}
		}
	}
	for _, e := range runs {
		if !slices.ContainsFunc(t.Steps, func(s StepEntry) bool { return s.RunningID == e.ID }) {
			t.Deleted = append(t.Deleted, e.ID)
		}
	}
	return t
}
