package annotators

import (
	"errors"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// madeUp is an annotator that adds what it is told to, or fails.
type madeUp struct {
	add map[string]any
	err error
}

func (a madeUp) Name() string               { return "MadeUpAnnotator" }
func (a madeUp) Configured() bool           { return true }
func (a madeUp) Info() core.ModuleInfo      { return core.ModuleInfo{Block: "MadeUp"} }
func (a madeUp) GetDefaultFields() []string { return nil }
func (a madeUp) Samples() []any             { return nil }
func (a madeUp) Annotate(*core.Store, core.APMessage) (core.APMessage, error) {
	return core.APMessage(a.add), a.err
}

// An annotator that fails says so and why, so an outage is not "nothing found".
func TestFailedAnnotatorRow(t *testing.T) {
	failing := madeUp{err: errors.New("lookup failed:\n" + strings.Repeat("x", 300) + "\u202e")}
	var rows []core.TraceRow
	annotateWith([]core.Annotator{failing}, core.NewStore(), core.APMessage{}, &rows)
	if len(rows) != 1 || rows[0].Result != core.ResultFailed || rows[0].Ms == nil {
		t.Fatalf("rows %+v", rows)
	}
	if d := rows[0].Detail; !strings.HasPrefix(d, "lookup failed: xxx") || len([]rune(d)) != core.RemoteTextLimit || strings.ContainsAny(d, "\n\u202e") {
		t.Errorf("detail %q", d)
	}
	// One that found nothing is not a failure.
	rows = nil
	annotateWith([]core.Annotator{madeUp{}}, core.NewStore(), core.APMessage{}, &rows)
	if len(rows) != 1 || rows[0].Result != core.ResultNothing || rows[0].Detail != "" {
		t.Errorf("rows %+v", rows)
	}
}

// A long address in a field is cut for the field, but its link is whole.
func TestLinkIsNotCut(t *testing.T) {
	link := "https://example.test/" + strings.Repeat("a", 400)
	var rows []core.TraceRow
	annotateWith([]core.Annotator{madeUp{add: map[string]any{"Made.Link": link}}}, core.NewStore(), core.APMessage{}, &rows)
	if len(rows) != 1 || len(rows[0].Fields) != 1 || len([]rune(rows[0].Fields[0][1])) != core.RemoteTextLimit {
		t.Fatalf("rows %+v", rows)
	}
	if got := rows[0].Links; len(got) != 1 || got[0] != link {
		t.Errorf("links %q", got)
	}
}

// Each module is told what the ones before it added, with no copy of the keys per module.
func TestRowsShowOnlyWhatEachModuleAdded(t *testing.T) {
	var rows []core.TraceRow
	annotateWith([]core.Annotator{madeUp{add: map[string]any{"A": "1"}}, madeUp{add: map[string]any{"A": "1", "B": "2"}}}, core.NewStore(), core.APMessage{"Old": "0"}, &rows)
	if len(rows) != 2 || len(rows[0].Fields) != 1 || rows[0].Fields[0][0] != "A" || len(rows[1].Fields) != 1 || rows[1].Fields[0][0] != "B" {
		t.Errorf("rows %+v", rows)
	}
}
