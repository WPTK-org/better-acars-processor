package app_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
)

// Segments with a hole between them are numbered from their own starts, and
// each annotation goes to its own line, with ids r<seq>.
func TestReplaySequenceAcrossSegments(t *testing.T) {
	r := newReplayEnv(t, distanceConfig, nil)
	hash := tarHash(t, distanceConfig)
	line := func(n int) string { return replayLine(n, "ABCDEFGHIJ") }
	// Numbers 1 and 2, then a pause, then 10 to 12.
	writeRecording(t, r.e.dir, 1, []string{line(1), line(2)}, map[int]string{2: tarAnnotation(hash, 25)})
	writeRecording(t, r.e.dir, 10, []string{line(3), line(4), line(5)}, map[int]string{11: tarAnnotation(hash, 3), 12: tarAnnotation(hash, 25)})
	job, result := r.replay(`{"range":"all"}`)
	if job["state"] != "done" || number(totalsOf(t, result, "running")["read"]) != 5 {
		t.Fatalf("job %v result %v", job, result)
	}
	_, rows := r.rows("?change=all")
	state := map[string]string{}
	for _, row := range rows {
		id := row["id"].(string)
		if id != fmt.Sprintf("r%d", number(row["seq"])) {
			t.Errorf("row %v has the id %s", row["seq"], id)
		}
		state[id] = row["outcome"].(map[string]any)["state"].(string)
	}
	want := map[string]string{"r1": "wouldsend", "r2": "filtered", "r10": "wouldsend", "r11": "wouldsend", "r12": "filtered"}
	if len(state) != len(want) {
		t.Errorf("rows %v", state)
	}
	for id, s := range want {
		if state[id] != s {
			t.Errorf("%s: %q, want %q (rows %v)", id, state[id], s, state)
		}
	}
}

// A segment whose lines cannot have the numbers it is given is left out whole
// and counted, rather than shown with the wrong annotations: the next segment
// starts before its last line would be, or its sidecar names a line past it.
func TestReplayUnnumberableSegmentIsLeftOut(t *testing.T) {
	line := func(n int) string { return replayLine(n, "ABCDEFGHIJ") }
	hash := tarHash(t, distanceConfig)
	for name, tc := range map[string]struct {
		first []string
		next  int
		ann   map[int]string
	}{
		"more lines than numbers": {first: []string{line(1), line(2), line(3), line(4)}, next: 3},
		"a sidecar past the last": {first: []string{line(1), line(2), line(3)}, next: 8, ann: map[int]string{6: tarAnnotation(hash, 25)}},
	} {
		r := newReplayEnv(t, distanceConfig, nil)
		next := tc.next
		writeRecording(t, r.e.dir, 1, tc.first, tc.ann)
		writeRecording(t, r.e.dir, next, []string{line(7), line(8)}, nil)
		job, result := r.replay(`{"range":"all"}`)
		source := result["source"].(map[string]any)
		if job["state"] != "done" || number(totalsOf(t, result, "running")["read"]) != 2 || number(source["unnumbered"]) != len(tc.first) {
			t.Errorf("%s: job %v source %v", name, job, source)
		}
		_, rows := r.rows("?change=all")
		for _, row := range rows {
			if number(row["seq"]) < next {
				t.Errorf("%s: a line of the segment that cannot be numbered: %v", name, row["seq"])
			}
		}
		// The last steps of a job read the config's path, which the next env sets.
		r.e.host.Close()
	}
}

// The rows of a page are at most 100, the total is the whole, and the kept rows
// of lines that did not change are capped.
func TestReplayRowLimits(t *testing.T) {
	lines := make([]string, 250)
	for i := range lines {
		lines[i] = replayLine(i+1, "ABCDEFGH")
	}
	r := newReplayEnv(t, replayConfig, lines)
	_, result := r.replay(`{"range":"all"}`)
	if number(result["same"]) != 250 {
		t.Fatalf("same: %v", result["same"])
	}
	total, rows := r.rows("?limit=1000")
	if total != 200 || len(rows) != 100 {
		t.Errorf("limit 1000: %d rows of %d, want 100 of 200 (the kept rows of lines that did not change)", len(rows), total)
	}
	_, second := r.rows("?limit=1000&offset=100")
	if len(second) != 100 || number(second[0]["seq"]) >= number(rows[99]["seq"]) {
		t.Errorf("second page: %d rows", len(second))
	}
	if _, beyond := r.rows("?offset=500"); len(beyond) != 0 {
		t.Errorf("past the end: %d rows", len(beyond))
	}
}

// Copies of a block that are far apart in recorded time are not merged, however
// fast or slowly the lines are read: the hold waits by the recorded time.
func TestReplayHoldFollowsRecordedTime(t *testing.T) {
	text := strings.Replace(replayConfig, "LogLevel: warn", "LogLevel: warn\n  ACARSHub:\n    Intake:\n      WaitForLongestSeconds: 30", 1)
	block := func(at int, body string) string {
		return fmt.Sprintf(`{"timestamp":%d,"tail":"N00001","label":"81","msgno":"M01A","text":%q}`, 1600000000+at, body)
	}
	r := newReplayEnv(t, text, []string{
		block(0, "ABCD"), block(5, "ABCDE"), // within the wait: one block
		block(100, "ABCDEF"), block(104, "ABCDEFG"), // far from the first two
	})
	for i := range 4 {
		job, result := r.replay(`{"range":"all"}`)
		running := totalsOf(t, result, "running")
		if job["state"] != "done" || number(running["read"]) != 4 || number(running["wouldSendTotal"]) != 2 || number(running["intakeTotal"]) != 2 {
			t.Fatalf("run %d: job %v totals %v", i, job, running)
		}
	}
}

// One line of a decoder with a wrong clock does not merge the blocks after it, which
// are an hour apart.
func TestReplayHoldAfterALineOfTheFuture(t *testing.T) {
	text := strings.Replace(replayConfig, "LogLevel: warn", "LogLevel: warn\n  ACARSHub:\n    Intake:\n      WaitForLongestSeconds: 30", 1)
	block := func(at int, body string) string {
		return fmt.Sprintf(`{"timestamp":%d,"tail":"N00001","label":"81","msgno":"M01A","text":%q}`, 1600000000+at, body)
	}
	r := newReplayEnv(t, text, []string{
		`{"timestamp":4102444800,"label":"H1","tail":"N00009","text":"ABCDEFGH"}`,
		block(0, "ABCD"), block(3600, "ABCDEF"), block(7200, "ABCDE"),
	})
	_, result := r.replay(`{"range":"all"}`)
	if running := totalsOf(t, result, "running"); number(running["wouldSendTotal"]) != 4 || number(running["intakeTotal"]) != 0 {
		t.Errorf("totals %v", running)
	}
}

// A recording of an earlier version can hold a line of up to 1 MiB, more than is taken
// in now, and JSON writes each "<" in six bytes. Such a line is skipped, the longest
// line that is taken in is replayed, and neither ends the replay.
func TestReplayOfLongLines(t *testing.T) {
	longest := replayLine(8, "")
	longest = replayLine(8, strings.Repeat("<", app.MaxLineBytes-len(longest)))
	r := newReplayEnv(t, replayConfig, []string{replayLine(6, "ABCDEFGH"), replayLine(7, strings.Repeat("<", 1<<20-100)), longest, replayLine(9, "ABCDEFGH")})
	job, result := r.replay(`{"range":"all"}`)
	if job["state"] != "done" {
		t.Fatalf("job: %v", job)
	}
	if running := totalsOf(t, result, "running"); number(running["read"]) != 4 || number(running["skipped"]) != 1 {
		t.Errorf("totals %v", running)
	}
	if _, rows := r.rows(""); len(rows) != 3 {
		t.Errorf("%d rows, want 3", len(rows))
	}
}

// A child that says a line longer than the host reads is killed and the job
// fails at once, not at the limit.
func TestReplayChildTooLongLine(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	r.e.host.SetChildArgs("-replay-child-toolong")
	exited := make(chan (<-chan struct{}), 1)
	r.e.host.OnChildStart(nil, func(_ *exec.Cmd, c <-chan struct{}) { exited <- c })
	started := time.Now()
	job, _ := r.replay(`{"range":"all"}`)
	if job["state"] != "failed" || job["error"] != "the replay helper ended without an answer" {
		t.Errorf("job: %v", job)
	}
	select {
	case <-<-exited:
	case <-time.After(5 * time.Second):
		t.Error("the child was not killed")
	}
	if took := time.Since(started); took > 10*time.Second {
		t.Errorf("took %s", took)
	}
}

// When one child fails, the other is stopped with it and the job says which.
func TestReplayFailureStopsTheOtherChild(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	r.draftOps(`[{"op":"set","path":["ACARSProcessorSettings","Timezone"],"value":"Nowhere/Land"}]`)
	var n atomic.Int64
	exits := make(chan (<-chan struct{}), 2)
	// The first child, the running config's, does nothing; the draft's fails.
	r.e.host.OnChildStart(func(cmd *exec.Cmd) {
		if n.Add(1) == 1 {
			cmd.Args = []string{cmd.Args[0], hangArg}
		}
	}, func(_ *exec.Cmd, c <-chan struct{}) { exits <- c })
	started := time.Now()
	job, _ := r.replay(`{"range":"all"}`)
	if job["state"] != "failed" || job["error"] != "the draft config does not pass the check" {
		t.Errorf("job: %v", job)
	}
	for range 2 {
		select {
		case <-<-exits:
		case <-time.After(5 * time.Second):
			t.Fatal("a child was left running")
		}
	}
	if took := time.Since(started); took > 10*time.Second {
		t.Errorf("took %s", took)
	}
}

// Lines dropped at intake by one config and kept by the other are paired by their
// numbers: the side that dropped them made no row, and is shown as having dropped
// them. (That the helper tells such a line soon, not at the end, is
// TestReplayChildSettlesLinesWhileBlocksAreHeld.)
func TestReplayLinesDroppedOnOneSide(t *testing.T) {
	r := newReplayEnv(t, replayConfig, []string{
		replayLine(1, "ABCDEFGH"),
		`{"timestamp":1600000002,"label":"Q0","tail":"N00002"}`, // dropped at intake by both
		replayLine(3, "ABCDEFGH"),
	})
	r.draftOps(`[{"op":"set","path":["ACARSProcessorSettings","ACARSHub","Intake","DropLabels"],"value":["H1","Q0"]}]`)
	job, result := r.replay(`{"range":"all"}`)
	if job["state"] != "done" {
		t.Fatalf("job: %v %v", job, result)
	}
	// Both lines the draft drops are ones the running config sends.
	if number(result["nolonger"]) != 2 || number(result["same"]) != 0 {
		t.Errorf("newly %v, nolonger %v, same %v", result["newly"], result["nolonger"], result["same"])
	}
	_, rows := r.rows("?change=nolonger")
	if len(rows) != 2 {
		t.Errorf("rows: %v", rows)
	}
	for _, row := range rows {
		if draft := row["draft"].(map[string]any)["outcome"].(map[string]any); draft["option"] != "intake" {
			t.Errorf("the draft's side: %v", draft)
		}
	}
}

// The recorder never leaves a gap inside a segment (TestReplayAfterRecorderPauseKeepsNumbers),
// so this is the defence for a file that has one. The newest segment has no next
// one to show a gap, so its sidecar does: lines
// 10 to 12 and then 20 to 22 in one segment cannot be numbered from its start,
// and are left out whole and counted, not shown as 10 to 15.
func TestReplayGapInsideTheNewestSegment(t *testing.T) {
	line := func(n int) string { return replayLine(n, "ABCDEFGHIJ") }
	hash := tarHash(t, distanceConfig)
	r := newReplayEnv(t, distanceConfig, nil)
	writeRecording(t, r.e.dir, 1, []string{line(1), line(2)}, nil)
	writeRecording(t, r.e.dir, 10, []string{line(3), line(4), line(5), line(6), line(7), line(8)}, map[int]string{21: tarAnnotation(hash, 3)})
	job, result := r.replay(`{"range":"all"}`)
	source := result["source"].(map[string]any)
	if job["state"] != "done" || number(totalsOf(t, result, "running")["read"]) != 2 || number(source["unnumbered"]) != 6 {
		t.Fatalf("job %v source %v", job, source)
	}
	_, rows := r.rows("?change=all")
	for _, row := range rows {
		if number(row["seq"]) >= 10 {
			t.Errorf("a line of the segment that cannot be numbered: %v", row["seq"])
		}
	}
}

// postsFromEnd makes the first replay's end start a second replay, with helpers
// that do not answer, at the moment between setting how it ended and telling the
// streams. It returns what the post answered.
func postsFromEnd(r *replayEnv) (answered func() *httptest.ResponseRecorder) {
	var once atomic.Bool
	hooked := make(chan *httptest.ResponseRecorder, 1)
	r.e.host.OnReplayFinal(func() {
		if !once.CompareAndSwap(false, true) {
			return
		}
		r.e.host.SetChildArgs("-replay-child-hang")
		hooked <- r.do("POST", "/api/replay", `{"range":"all"}`)
	})
	// The second replay's helpers are stopped before the Host closes.
	r.t.Cleanup(func() { r.do("DELETE", "/api/replay", "") })
	return func() *httptest.ResponseRecorder { return <-hooked }
}

// A replay that has ended is not busy when its end is told: the slot was given
// back before, so a replay posted from the end is accepted.
func TestReplayNotBusyOnceItsEndIsShown(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	answered := postsFromEnd(r)
	if w := r.do("POST", "/api/replay", `{"range":"all"}`); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := answered(); w.Code != http.StatusAccepted {
		t.Errorf("a replay posted as the one before ends: %d %s", w.Code, w.Body)
	}
}

// A replay that has set how it ended and is about to tell the streams does not
// write that onto a newer replay started in between, nor tell the streams after
// the newer one began.
func TestReplayEndDoesNotTouchANewerJob(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	heard := r.e.host.ReplayEvents(t)
	answered := postsFromEnd(r)
	if w := r.do("POST", "/api/replay", `{"range":"all"}`); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := answered(); w.Code != http.StatusAccepted {
		t.Fatalf("a replay once the slot is free: %d %s", w.Code, w.Body)
	}
	for range 30 {
		answer := decode(t, r.do("GET", "/api/replay", "").Body)
		if job, _ := answer["job"].(map[string]any); job["id"] != "p2" || job["state"] != "running" || job["error"] != nil {
			t.Fatalf("the newer replay was given the end of the older: %v", job)
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, job := range heard() {
		if job.ID == "p1" && job.State != app.ReplayRunning {
			t.Errorf("the streams were told how the older replay ended after the newer began: %+v", job)
		}
	}
	if w := r.do("DELETE", "/api/replay", ""); w.Code != http.StatusNoContent {
		t.Errorf("Stop of the newer replay: %d %s", w.Code, w.Body)
	}
	r.wait()
}

// The snapshot a replay starts with is told to the streams before any the run
// makes: a run that has counted its lines as the start finishes is not followed
// by a snapshot that says none.
func TestReplayStartIsToldBeforeTheRun(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	heard := r.e.host.ReplayEvents(t)
	r.e.host.OnReplayStart(func(setTotal func(int)) { setTotal(7) })
	job, _ := r.replay(`{"range":"all"}`)
	if job["state"] != "done" {
		t.Fatalf("job %v", job)
	}
	seven := false
	for _, ev := range heard() {
		switch {
		case ev.Total == 7:
			seven = true
		case ev.Total == 0 && seven:
			t.Errorf("the start was told after a later snapshot: %+v", ev)
		}
	}
	if !seven {
		t.Error("the later snapshot was not told")
	}
}

// A recording that loses a segment between the plan and the feed fails the job
// with that reason, not with the helpers' that the feeder killed.
func TestReplayRecordingChangedIsSaid(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	var once atomic.Bool
	r.e.host.OnChildStart(func(*exec.Cmd) {
		if !once.CompareAndSwap(false, true) {
			return
		}
		files, _ := filepath.Glob(filepath.Join(r.e.dir, "recording", "*"))
		for _, f := range files {
			if err := os.Remove(f); err != nil {
				t.Error(err)
			}
		}
	}, nil)
	job, _ := r.replay(`{"range":"all"}`)
	if job["state"] != "failed" || job["error"] != "the recording changed while it was read" {
		t.Errorf("job: %v", job)
	}
}
