package app

import (
	"os/exec"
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
	seq := h.rawLines.Add("test", []byte(line))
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

// OnReplayReleased calls hook when a replay has given its slot back and has not
// yet said how it ended.
func (h *Host) OnReplayReleased(hook func()) { h.replay.afterRelease = hook }
