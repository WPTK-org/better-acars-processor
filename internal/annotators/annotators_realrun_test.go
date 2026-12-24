package annotators

import (
	"slices"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// An annotator that gives one address under two names (its own and the shared
// one) gets one link in its row, not two that read the same.
func TestOneLinkForOneAddress(t *testing.T) {
	link := "https://example.test/map?icao=abc123"
	var rows []core.TraceRow
	annotateWith([]core.Annotator{madeUp{add: map[string]any{
		"Made.MapLink":                        link,
		core.ACARSProcessorPrefix + "MapLink": link,
		"Made.OtherLink":                      "https://example.test/other",
	}}}, core.NewStore(), core.APMessage{}, &rows)
	if len(rows) != 1 || len(rows[0].Fields) != 3 {
		t.Fatalf("rows %+v", rows)
	}
	if got := rows[0].Links; len(got) != 2 || !slices.Contains(got, link) || !slices.Contains(got, "https://example.test/other") {
		t.Errorf("links %q, want each address once", got)
	}
}

// A renamed field is carried under its old name too for one release. The row
// lists the name to use; the old one is listed only when it came by itself.
func TestOldNameOfARenamedFieldIsNotListed(t *testing.T) {
	if len(core.RenamedFields) == 0 {
		t.Skip("no field is renamed in this release")
	}
	names := func(row core.TraceRow) (out []string) {
		for _, field := range row.Fields {
			out = append(out, field[0])
		}
		return out
	}

	for now, before := range core.RenamedFields {
		t.Run(now, func(t *testing.T) {
			var rows []core.TraceRow
			have := annotateWith([]core.Annotator{madeUp{add: map[string]any{now: "42", before: "42", "Made.Other": "x"}}}, core.NewStore(), core.APMessage{}, &rows)
			if len(rows) != 1 {
				t.Fatalf("rows %+v", rows)
			}
			if got := names(rows[0]); slices.Contains(got, before) || !slices.Contains(got, now) || len(got) != 2 {
				t.Errorf("fields %q: want %q and Made.Other, not %q", got, now, before)
			}
			// The message still carries both: only the list leaves the old one out.
			if _, ok := have[before]; !ok {
				t.Errorf("the old name %q is gone from the message", before)
			}

			// A later module is not told that the old name is new.
			rows = nil
			annotateWith([]core.Annotator{
				madeUp{add: map[string]any{now: "42", before: "42"}},
				madeUp{add: map[string]any{"Made.Later": "y"}},
			}, core.NewStore(), core.APMessage{}, &rows)
			if len(rows) != 2 || !slices.Equal(names(rows[1]), []string{"Made.Later"}) {
				t.Errorf("the second row lists %q, want only Made.Later", names(rows[len(rows)-1]))
			}

			// By itself the old name is what there is, so it is listed.
			rows = nil
			annotateWith([]core.Annotator{madeUp{add: map[string]any{before: "42"}}}, core.NewStore(), core.APMessage{}, &rows)
			if len(rows) != 1 || !slices.Equal(names(rows[0]), []string{before}) {
				t.Errorf("fields %q, want the old name when it is all there is", names(rows[0]))
			}

			// A change to the old name alone is shown, though the new name is in the message from an earlier step.
			rows = nil
			annotateWith([]core.Annotator{
				madeUp{add: map[string]any{now: "42", before: "42"}},
				madeUp{add: map[string]any{before: "43"}},
			}, core.NewStore(), core.APMessage{}, &rows)
			if len(rows) != 2 || !slices.Equal(names(rows[1]), []string{before}) {
				t.Errorf("the second row lists %q, want the changed old name %q", names(rows[len(rows)-1]), before)
			}
		})
	}
}
