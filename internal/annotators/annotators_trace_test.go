package annotators_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// An annotator's row says whether it added fields, which, and how long it took.
func TestAnnotateTraceCountsAddedFields(t *testing.T) {
	step := annotators.AnnotateStep{Label: annotators.LabelAnnotator{Enabled: true, Descriptions: map[string]string{
		"H1": "A made up\nlabel with a bell \u0007 " + strings.Repeat("x", 300),
	}}}
	m := core.APMessage{core.ACARSProcessorPrefix + "Label": "H1"}
	var rows []core.TraceRow
	got := step.AnnotateTraced(core.NewStore(), m, &rows)
	if len(rows) != 1 {
		t.Fatalf("rows %+v", rows)
	}
	row := rows[0]
	if row.Kind != core.KindAnnotate || row.Module != "LabelAnnotator" || row.Result != core.ResultAdded || row.Ms == nil {
		t.Errorf("row %+v", row)
	}
	if len(row.Fields) == 0 {
		t.Fatalf("no fields in %+v", row)
	}
	for _, field := range row.Fields {
		if _, ok := got[field[0]]; !ok {
			t.Errorf("%s was not added", field[0])
		}
		if len([]rune(field[1])) > core.RemoteTextLimit || strings.ContainsAny(field[1], "\n\a") {
			t.Errorf("%s is %q", field[0], field[1])
		}
	}
	// Run again on what it has: nothing is new.
	rows = nil
	step.AnnotateTraced(core.NewStore(), got, &rows)
	if len(rows) != 1 || rows[0].Result != core.ResultNothing || len(rows[0].Fields) != 0 {
		t.Errorf("rows %+v", rows)
	}
	// Without rows it is the same call as before.
	if plain := step.Annotate(core.NewStore(), core.APMessage{core.ACARSProcessorPrefix + "Label": "H1"}); len(plain) != len(got) {
		t.Errorf("%d fields, want %d", len(plain), len(got))
	}
}

// An annotator that replaces a field that was there is reported as having added
// it, and a value that is not one clean address is not offered as a link.
func TestAnnotatorOverwriteIsAdded(t *testing.T) {
	label := func(description string) annotators.AnnotateStep {
		return annotators.AnnotateStep{Label: annotators.LabelAnnotator{Enabled: true, Descriptions: map[string]string{"H1": description}}}
	}
	first := core.APMessage{core.ACARSProcessorPrefix + "Label": "H1"}
	var rows []core.TraceRow
	label("made up old").AnnotateTraced(core.NewStore(), first, &rows)
	if len(rows) != 1 || len(rows[0].Fields) == 0 {
		t.Fatalf("rows %+v", rows)
	}
	key := rows[0].Fields[0][0]

	rows = nil
	label("made up new").AnnotateTraced(core.NewStore(), first, &rows)
	if len(rows) != 1 || rows[0].Result != core.ResultAdded || !slices.ContainsFunc(rows[0].Fields, func(f [2]string) bool { return f == [2]string{key, "made up new"} }) {
		t.Errorf("an overwrite gave %+v", rows)
	}

	for description, want := range map[string]bool{
		"https://example.invalid/ok":       true,
		"https://example.invalid/a b":      false,
		"https://example.invalid/a\u200bb": false,
		"https://example.invalid/a\nb":     false,
	} {
		rows = nil
		label(description).AnnotateTraced(core.NewStore(), core.APMessage{core.ACARSProcessorPrefix + "Label": "H1"}, &rows)
		if len(rows) != 1 || (len(rows[0].Links) > 0) != want {
			t.Errorf("%q: links %v", description, rows[0].Links)
		}
	}
}
