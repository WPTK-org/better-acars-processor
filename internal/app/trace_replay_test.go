package app

import (
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// A replay looks nothing up, and its annotate rows are skipped, not "nothing".
// Only a pipeline with a record store feeds the counts, and a replay has none.
func TestReplayAnnotateRowsAreSkipped(t *testing.T) {
	StepCounts.clear()
	t.Cleanup(StepCounts.clear)
	steps := []config.ProcessingStep{{Annotate: annotators.AnnotateStep{Label: annotators.LabelAnnotator{Enabled: true}}}}
	message := func() core.APMessageQeueueItem {
		return core.APMessageQeueueItem{APMessage: core.APMessage{core.ACARSProcessorPrefix + "Label": "H1"}, Trace: core.NewTrace()}
	}
	p := NewPipeline(steps, core.NewStore())
	p.noAnnotate = true
	item := message()
	p.Process(item)
	got := item.Trace.Snapshot()
	if len(got.Rows) != 1 || got.Rows[0].Result != core.ResultSkipped {
		t.Fatalf("rows %+v", got.Rows)
	}
	if n := len(StepCounts.Snapshot()); n != 0 {
		t.Errorf("a replay fed the live counts: %v", StepCounts.Snapshot())
	}
	// With a store, a skipped row is not counted as a module that found nothing.
	p.Records = NewRecordStore(time.Now())
	p.Process(message())
	if got := StepCounts.Snapshot()["s1"]; got.Nothing != 0 || got.Added != 0 {
		t.Errorf("s1 = %+v: an annotator that did not run was counted", got)
	}
}
