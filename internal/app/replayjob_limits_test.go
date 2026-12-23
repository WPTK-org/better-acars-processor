package app_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
)

// The limits that protect the program are variables, so that each is tested at a
// size the suite can run.

// A recording over the cap is replayed by its newest lines, and the result says
// the replay was capped.
func TestReplayLineCap(t *testing.T) {
	defer app.SetReplayMaxLines(10)()
	lines := make([]string, 30)
	for i := range lines {
		lines[i] = replayLine(i+1, "ABCDEFGH")
	}
	r := newReplayEnv(t, replayConfig, lines)
	job, result := r.replay(`{"range":"all"}`)
	source, _ := result["source"].(map[string]any)
	if job["state"] != "done" || number(source["lines"]) != 10 || source["capped"] != true || number(totalsOf(t, result, "running")["read"]) != 10 {
		t.Fatalf("job %v source %v", job, source)
	}
	_, rows := r.rows("?change=all&limit=100")
	if len(rows) != 10 {
		t.Fatalf("%d rows, want 10", len(rows))
	}
	for _, row := range rows {
		if number(row["seq"]) <= 20 {
			t.Errorf("line %v is not among the newest 10", row["seq"])
		}
	}
}

// More changed rows than the cap are counted, and the rows kept stop at the cap.
func TestReplayChangedRowCap(t *testing.T) {
	defer app.SetMaxChangedRows(5)()
	lines := make([]string, 20)
	for i := range lines {
		lines[i] = replayLine(i+1, "ABCDE")
	}
	r := newReplayEnv(t, replayConfig, lines)
	r.draftOps(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":8}]`)
	job, result := r.replay(`{"range":"all"}`)
	if job["state"] != "done" || number(result["nolonger"]) != 20 {
		t.Fatalf("job %v result %v", job, result)
	}
	if total, rows := r.rows("?change=nolonger&limit=100"); total != 5 || len(rows) != 5 {
		t.Errorf("%d rows kept of %d, want the cap of 5", len(rows), total)
	}
}

// A preview that runs past its limit ends with the reason, and the helper is
// stopped.
func TestPreviewLimit(t *testing.T) {
	r, _ := previewSetup(t, replayConfig, "ABCDEFGH")
	r.e.host.SetPreviewTimes(20*time.Millisecond, time.Millisecond)
	r.e.host.SetChildArgs("-replay-child-hang")
	r.e.host.SetReplayLimits(time.Minute, 300*time.Millisecond)
	r.draftOps(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":8}]`)
	var status map[string]any
	waitFor(t, "the preview to end", func() bool {
		data, _ := json.Marshal(r.e.host.Status().Preview)
		status = nil
		_ = json.Unmarshal(data, &status)
		return status != nil && status["state"] != "running"
	})
	if status["state"] != "failed" || status["reason"] != "the preview took too long and was stopped" {
		t.Errorf("status: %v", status)
	}
}

// The replay event is sent as a job's state changes: when it starts, as it goes,
// and always when it ends.
func TestReplayEventsFollowTheJob(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	heard := r.e.host.ReplayEvents(t)
	job, _ := r.replay(`{"range":"all"}`)
	// The end is told just after it is set.
	waitFor(t, "the last event", func() bool {
		events := heard()
		return len(events) > 0 && events[len(events)-1].State == app.ReplayDone
	})
	events := heard()
	var states []string
	for _, event := range events {
		if event.ID != job["id"] {
			t.Errorf("an event of another job: %+v", event)
		}
		states = append(states, event.State)
	}
	if states[0] != app.ReplayRunning || len(states) < 2 {
		t.Errorf("the events say %v, want running first and done last", states)
	}
	if last := events[len(events)-1]; last.Total != len(replayLines()) || last.Done.Running != last.Total {
		t.Errorf("the last event: %+v", last)
	}
}
