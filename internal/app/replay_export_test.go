package app

import (
	"encoding/json"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// ChildEnvironment is childEnvironment, for tests in app_test.
var ChildEnvironment = childEnvironment

// SetChildArgs makes the Host start its helper with these arguments instead of
// the usual one, which a test uses to start one that does not answer.
func (h *Host) SetChildArgs(args ...string) { h.replay.args = args }

// SetReplayLimits sets how long a replay and a preview may run.
func (h *Host) SetReplayLimits(replay, preview time.Duration) {
	h.replay.replayLimit, h.replay.previewLimit = replay, preview
}

// SetPreviewTimes sets how long the preview waits after a write to the draft,
// and the least time between two of its runs.
func (h *Host) SetPreviewTimes(debounce, gap time.Duration) {
	h.preview.debounce, h.preview.gap = debounce, gap
}

// PreviewChildren is how many helpers the preview has started.
func (h *Host) PreviewChildren() int { return int(h.preview.children.Load()) }

// OnChildStart calls before with each helper before it starts and started with
// it and a channel that closes when it has ended.
func (h *Host) OnChildStart(before func(cmd *exec.Cmd), started func(cmd *exec.Cmd, exited <-chan struct{})) {
	h.replay.beforeStart, h.replay.started = before, started
}

// AddRingLine puts a line in the raw-line ring as a source would, with what the
// annotators added to it, and returns its number.
func (h *Host) AddRingLine(line string, ann Annotations) int64 {
	seq := h.rawLines.Add("test", "", []byte(line))
	h.rawLines.Annotated(seq, ann)
	return seq
}

// OptionsHash is optionsHash, for tests in app_test.
var OptionsHash = optionsHash

// HoldJob takes the Host's job slot as Apply, Restore and Reload do, and returns
// what gives it back.
func (h *Host) HoldJob() (release func()) {
	h.jobs.mu.Lock()
	h.jobs.busy = true
	h.jobs.mu.Unlock()
	return func() {
		h.jobs.mu.Lock()
		h.jobs.busy = false
		h.jobs.mu.Unlock()
	}
}

// OnReplayFinal calls hook when a replay has set how it ended and has not yet told
// the streams, with the slot given back.
func (h *Host) OnReplayFinal(hook func()) { h.replay.afterFinal = hook }

// OnReplayStart calls hook with a new replay's job once its start has been told to
// the streams and the locks are free, before the run begins. SetReplayTotal sets
// the job's total as the run does.
func (h *Host) OnReplayStart(hook func(setTotal func(total int))) {
	h.replay.afterStart = func(job *ReplayJob) {
		hook(func(total int) { h.setReplay(job, func(j *ReplayJob) { j.Total = total }, false) })
	}
}

// ReplayEvents collects the replay events the Host sends from now on, and returns
// what has come so far when it is called.
func (h *Host) ReplayEvents(t *testing.T) func() []ReplayJob {
	t.Helper()
	client, ok := h.hub.add()
	if !ok {
		t.Fatal("no room for another stream")
	}
	var (
		mu   sync.Mutex
		jobs []ReplayJob
	)
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			select {
			case <-done:
				return
			case ev := <-client.c:
				if ev.name != EventReplay {
					continue
				}
				var body struct {
					Replay ReplayJob `json:"replay"`
				}
				if err := json.Unmarshal(ev.data, &body); err == nil {
					mu.Lock()
					jobs = append(jobs, body.Replay)
					mu.Unlock()
				}
			}
		}
	}()
	t.Cleanup(func() {
		close(done)
		<-finished
		h.hub.remove(client)
	})
	return func() []ReplayJob {
		mu.Lock()
		defer mu.Unlock()
		return append([]ReplayJob(nil), jobs...)
	}
}

// ConfigureRecording sets the recording of the Host's own folder as a start does:
// megabytes is Recording.KeepMegabytes, and 0 is off, with what is kept shown.
func (h *Host) ConfigureRecording(megabytes int) {
	h.rawLines.Configure(h.recordingDir(), megabytes)
}

// SetReplayMaxLines sets the most lines a replay runs.
func SetReplayMaxLines(n int) (restore func()) {
	old := replayMaxLines
	replayMaxLines = n
	return func() { replayMaxLines = old }
}

// SetMaxChangedRows sets how many rows of lines a draft changes a result keeps.
func SetMaxChangedRows(n int) (restore func()) {
	old := maxChangedRows
	maxChangedRows = n
	return func() { maxChangedRows = old }
}

// SetUnsettledHook sets what the helper tells how many lines it holds unsettled.
func SetUnsettledHook(f func(n int)) { unsettledHook = f }
