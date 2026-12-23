package app

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
	"gopkg.in/yaml.v3"
)

// The jobs that replace the running config: Apply puts the draft in its place,
// Restore swaps the config with the one before it, and Reload takes up the file
// as it is on disk. One runs at a time. Each goes through four stages, and the
// Run is stopped and started in the last of them, in this process, while the
// web server goes on answering.

// The kinds of job.
const (
	JobApply   = "apply"
	JobRestore = "restore"
	JobReload  = "reload"
)

// The states of a job. A refused check and a failed step are different: the
// first says what is wrong with the config, the second what went wrong in doing it.
const (
	JobRunning     = "running"
	JobDone        = "done"
	JobCheckFailed = "checkfailed"
	JobFailed      = "failed"
)

// jobStages are what the four stages are called. Reload goes from the first
// to the last.
var jobStages = []string{"Checking draft", "Keeping previous", "Replacing config", "Restarting"}

// ApplyJob is a job as the page is shown it. The names are part of the HTTP API
// (and of the status and the apply event).
type ApplyJob struct {
	ID             string     `json:"id"`
	Kind           string     `json:"kind"`
	Stage          int        `json:"stage"`
	Stages         []string   `json:"stages"`
	StageStartedAt time.Time  `json:"stageStartedAt"`
	State          string     `json:"state"`
	Lines          []string   `json:"lines"`
	Changes        int        `json:"changes"`
	StartedAt      time.Time  `json:"startedAt"`
	EndedAt        *time.Time `json:"endedAt"`
	RunningSince   *time.Time `json:"runningSince"`
}

// jobState is the Host's one job: the one that runs, or the last that did.
type jobState struct {
	mu   sync.Mutex
	busy bool
	// A replay runs. It holds the slot against Apply, Restore, Reload and another
	// replay, but not against edits of the draft, so it is not busy.
	replaying bool
	// The Host is closing: no job starts.
	closing bool
	seq     int
	job     *ApplyJob
	parent  context.Context
}

// snapshot is a copy of the job, nil when there has been none.
func (s *jobState) snapshot() *ApplyJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job == nil {
		return nil
	}
	job := *s.job
	job.Lines = slices.Clone(job.Lines)
	return &job
}

// isBusy tells whether Apply, Restore or Reload runs, which the draft routes
// refuse to write during.
func (s *jobState) isBusy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy
}

// occupied tells whether any job holds the slot, a replay too.
func (s *jobState) occupied() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy || s.replaying || s.closing
}

// context is what the run is to last for: the program's, as the Host was
// started with.
func (s *jobState) context() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.parent == nil {
		// shortcut: a Host that was never started has no program context, so the
		// run a job starts lasts until the Host stops it; give it one if a caller
		// other than RunProgram ever applies a config before a first start.
		return context.Background()
	}
	return s.parent
}

// applyStatus is the job for the status: null while there has been none.
func (h *Host) applyStatus() any {
	if job := h.jobs.snapshot(); job != nil {
		return job
	}
	return nil
}

// jobRefusal is why a job was not started.
type jobRefusal struct {
	status int
	code   string
	extra  map[string]any
}

// jobRequest is what a job is asked to do.
type jobRequest struct {
	kind string
	// rev is the draft the page worked on, for Apply.
	rev         string
	overwrite   bool
	dropWaiting bool
}

// jobPlan is what a job works on, fixed when it was accepted.
type jobPlan struct {
	kind      string
	draft     []byte
	running   []byte
	overwrite bool
}

// updateJob changes the job and sends it to the open streams. A job that ends is
// no longer busy by the time anyone is told.
func (h *Host) updateJob(change func(*ApplyJob), end bool) {
	s := &h.jobs
	s.mu.Lock()
	change(s.job)
	if end {
		now := timeNow().UTC()
		s.job.EndedAt = &now
		s.busy = false
	}
	job := *s.job
	job.Lines = slices.Clone(job.Lines)
	s.mu.Unlock()
	h.PublishEvent(EventApply, map[string]any{"apply": job})
}

// stage says which stage the job is in.
func (h *Host) stage(n int) {
	h.updateJob(func(j *ApplyJob) { j.Stage, j.StageStartedAt = n, timeNow().UTC() }, false)
}

// endJob finishes the job in state, with lines to show.
func (h *Host) endJob(state string, lines []string) {
	if lines == nil {
		lines = []string{}
	}
	h.updateJob(func(j *ApplyJob) { j.State, j.Lines = state, lines }, true)
}

// jobBusy answers a draft write that is made while a job runs; it reports
// whether it did. The caller holds the draft's lock, which a job takes before
// it is accepted, so no write can start between the two.
func (h *Host) jobBusy(w http.ResponseWriter) bool {
	if h.jobs.isBusy() {
		authError(w, http.StatusConflict, "busy", nil)
		return true
	}
	return false
}

// waitingDelayed is how many delayed sends the run holds in memory, which a
// restart loses.
func (h *Host) waitingDelayed() int {
	if r := h.run(); r != nil && r.Queue != nil && r.Queue.State != nil {
		return r.Queue.State.WaitingDelayed()
	}
	return 0
}

// startJob accepts a job and starts it, or says why not. The draft's lock is
// held from the checks to the moment the job is busy, so the draft cannot
// change in between.
func (h *Host) startJob(req jobRequest) (ApplyJob, *jobRefusal) {
	refuse := func(status int, code string, extra map[string]any) (ApplyJob, *jobRefusal) {
		return ApplyJob{}, &jobRefusal{status, code, extra}
	}
	// A reader of standard input cannot be stopped and started again.
	if h.opts.Interactive {
		return refuse(http.StatusConflict, "readonly", map[string]any{"reason": "reading standard input"})
	}
	// Reload writes no file, so a folder that cannot be written does not stop it.
	if req.kind != JobReload {
		if reason := h.readOnlyReason(true); reason != "" {
			return refuse(http.StatusConflict, "readonly", map[string]any{"reason": reason})
		}
	}
	running, _, gen := h.runningConfig()
	f := &h.files
	f.mu.Lock()
	defer f.mu.Unlock()
	if h.jobs.occupied() {
		return refuse(http.StatusConflict, "busy", nil)
	}
	plan := jobPlan{kind: req.kind, running: running, overwrite: req.overwrite}
	changes := 0
	switch req.kind {
	case JobApply:
		h.load(running, gen)
		if f.data == nil {
			return refuse(http.StatusNotFound, "no_draft", nil)
		}
		if req.rev != revOf(f.data) {
			return refuse(http.StatusConflict, "rev", map[string]any{"draft": h.draftView(running, gen)})
		}
		if !req.overwrite && changedOnDisk(core.ConfigFilePath, running) {
			disk, _ := os.ReadFile(core.ConfigFilePath)
			return refuse(http.StatusConflict, "file_changed", map[string]any{"diff": maskedDiff(running, disk, filepath.Dir(core.ConfigFilePath))})
		}
		plan.draft = slices.Clone(f.data)
		changes = len(config.Changes(running, f.data, f.table))
	case JobRestore:
		if !exists(h.previousPath()) {
			return refuse(http.StatusNotFound, "no_previous", nil)
		}
	}
	if n := h.waitingDelayed(); n > 0 {
		if !req.dropWaiting {
			return refuse(http.StatusConflict, "waiting", map[string]any{"count": n})
		}
		log.Warn(core.Attention("%d messages are waiting out a send delay and are dropped by the restart", n))
	}
	s := &h.jobs
	s.mu.Lock()
	s.busy = true
	s.seq++
	now := timeNow().UTC()
	s.job = &ApplyJob{
		ID: "j" + strconv.Itoa(s.seq), Kind: req.kind, Stage: 1, Stages: slices.Clone(jobStages), StageStartedAt: now,
		State: JobRunning, Lines: []string{}, Changes: changes, StartedAt: now,
	}
	job := *s.job
	s.mu.Unlock()
	h.PublishEvent(EventApply, map[string]any{"apply": job})
	go h.work(plan)
	return job, nil
}

// work does a job: the files, then the restart.
func (h *Host) work(plan jobPlan) {
	var data []byte
	var notices []string
	var ok bool
	switch plan.kind {
	case JobApply:
		data, ok = h.applyFiles(plan)
	case JobRestore:
		data, ok = h.restoreFiles(plan)
	default:
		data, notices, ok = h.reloadFile()
	}
	if !ok {
		return
	}
	h.restart(data, notices)
	// The draft is read again for the config that runs now.
	h.publishDraft(h.currentDraft())
}

// fileReason says what went wrong with a file without naming it.
func fileReason(err error) string {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	return err.Error()
}

// readConfigFile reads a file of the config folder; one that is not there is
// not an error.
func readConfigFile(path string) (data []byte, existed bool, err error) {
	data, err = os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return data, err == nil, err
}

// writeAtomic is core.WriteAtomic; a test replaces it to make a write fail.
var writeAtomic = core.WriteAtomic

// writeConfigFile replaces a file of the config folder, trying again for a short
// while when the replacement is refused.
//
// shortcut: Windows refuses to replace a file while another handle to it is
// open, and the status reads config.yaml now and then, so a write that fails is
// tried again for about half a second; a lock that lasts longer (an editor, a
// scanner) still fails the stage, with the files as they were.
func writeConfigFile(path string, data []byte) (err error) {
	write := writeAtomic
	for try := range 6 {
		if try > 0 {
			time.Sleep(100 * time.Millisecond)
		}
		if err = write(path, data); err == nil {
			return nil
		}
	}
	return err
}

// putBack undoes the write of config.previous.yaml: the file as it was, or none.
func putBack(path string, old []byte, existed bool) {
	var err error
	if existed {
		err = writeConfigFile(path, old)
	} else {
		err = removeFile(path)
	}
	if err != nil {
		log.Error(core.Attention("config.previous.yaml could not be put back as it was: %v", err))
	}
}

// applyFiles is stages 1 to 3 of Apply. It returns the config to start, and
// whether to go on. Whatever fails before stage 3 has written leaves the files as
// they were; a failure at stage 3 puts back what stage 2 wrote.
func (h *Host) applyFiles(plan jobPlan) ([]byte, bool) {
	dir, path := filepath.Dir(core.ConfigFilePath), core.ConfigFilePath
	if lines, exit := CheckBytes(plan.draft, dir, h.draftPath()); exit != 0 {
		h.endJob(JobCheckFailed, lines)
		return nil, false
	}
	// config.previous.yaml is written before config.yaml is replaced, and holds
	// the whole of what is replaced. What is on disk now is read again: a hand
	// edit since the page last looked is kept in it, not lost.
	h.stage(2)
	disk, existed, err := readConfigFile(path)
	if err != nil {
		h.endJob(JobFailed, []string{"config.yaml cannot be read: " + fileReason(err)})
		return nil, false
	}
	// shortcut: a hand edit made between this read and the replace below is not
	// seen; the window is a few milliseconds and the previous file holds what was read.
	if !plan.overwrite && existed && revOf(disk) != revOf(plan.running) {
		h.endJob(JobFailed, []string{"config.yaml was changed outside the interface just now, so nothing was changed: load the file on disk, or apply anyway"})
		return nil, false
	}
	prev := h.previousPath()
	old, hadPrev, err := readConfigFile(prev)
	if err != nil {
		h.endJob(JobFailed, []string{"config.previous.yaml cannot be read: " + fileReason(err)})
		return nil, false
	}
	if err := writeConfigFile(prev, disk); err != nil {
		h.endJob(JobFailed, []string{"config.previous.yaml cannot be written: " + fileReason(err)})
		return nil, false
	}
	h.stage(3)
	if err := writeConfigFile(path, plan.draft); err != nil {
		putBack(prev, old, hadPrev)
		h.endJob(JobFailed, []string{"config.yaml cannot be replaced: " + fileReason(err)})
		return nil, false
	}
	// The draft is the config now. A file that cannot be removed is read again
	// at the next load, which finds nothing in it that is not running.
	f := &h.files
	f.mu.Lock()
	if err := removeFile(h.draftPath()); err != nil {
		log.Warn(core.Attention("the draft file could not be removed: %v", err))
	}
	f.data, f.table = nil, nil
	f.mu.Unlock()
	h.publishDraft(nil)
	return plan.draft, true
}

// restoreFiles is stages 1 to 3 of Restore: the previous config and the config
// change places, so that a Restore can itself be undone.
func (h *Host) restoreFiles(plan jobPlan) ([]byte, bool) {
	dir, path, prev := filepath.Dir(core.ConfigFilePath), core.ConfigFilePath, h.previousPath()
	before, existed, err := readConfigFile(prev)
	if err != nil || !existed {
		h.endJob(JobFailed, []string{"config.previous.yaml cannot be read"})
		return nil, false
	}
	if lines, exit := CheckBytes(before, dir, prev); exit != 0 {
		h.endJob(JobCheckFailed, lines)
		return nil, false
	}
	h.stage(2)
	disk, _, err := readConfigFile(path)
	if err != nil {
		h.endJob(JobFailed, []string{"config.yaml cannot be read: " + fileReason(err)})
		return nil, false
	}
	if err := writeConfigFile(prev, disk); err != nil {
		h.endJob(JobFailed, []string{"config.previous.yaml cannot be written: " + fileReason(err)})
		return nil, false
	}
	h.stage(3)
	if err := writeConfigFile(path, before); err != nil {
		putBack(prev, before, true)
		h.endJob(JobFailed, []string{"config.yaml cannot be replaced: " + fileReason(err)})
		return nil, false
	}
	return before, true
}

// reloadFile is stage 1 of Reload: the file as it is on disk, checked. It
// writes nothing.
func (h *Host) reloadFile() (data []byte, notices []string, ok bool) {
	dir, path := filepath.Dir(core.ConfigFilePath), core.ConfigFilePath
	data, notices, err := config.ReadFile(path, true)
	if err != nil {
		lines, _ := checkLines(notices, err, path)
		h.endJob(JobCheckFailed, lines)
		return nil, nil, false
	}
	if lines, exit := CheckBytes(data, dir, path); exit != 0 {
		h.endJob(JobCheckFailed, append(prefixed("warning: ", notices), lines...))
		return nil, nil, false
	}
	return data, notices, true
}

// restart is stage 4: the Run is stopped and another is started on data. A
// start that fails leaves no Run, with the new config in place, for Restore.
func (h *Host) restart(data []byte, notices []string) {
	h.stage(4)
	parent := h.jobs.context()
	if parent.Err() != nil {
		h.endJob(JobFailed, []string{"the program is stopping"})
		return
	}
	h.Stop()
	if err := h.Start(parent, data, filepath.Dir(core.ConfigFilePath), core.ConfigFilePath, notices...); err != nil {
		_, lines := h.State()
		if len(lines) == 0 {
			lines = checkErrorLines(err)
		}
		h.endJob(JobFailed, lines)
		return
	}
	since := h.runStartedAt().UTC()
	h.updateJob(func(j *ApplyJob) { j.State, j.Lines, j.RunningSince = JobDone, []string{}, &since }, true)
}

// reloadFromSignal is what SIGHUP does: the file is loaded again and waiting
// sends are dropped, as nobody is there to be asked.
func (h *Host) reloadFromSignal() {
	log.Info(core.Content("reloading %s", core.ConfigFilePath))
	if _, refusal := h.startJob(jobRequest{kind: JobReload, dropWaiting: true}); refusal != nil {
		log.Warn(core.Attention("not reloaded: %s", refusalText(refusal)))
	}
}

// refusalText says in a word why a job was refused.
func refusalText(r *jobRefusal) string {
	if reason, ok := r.extra["reason"].(string); ok {
		return r.code + ": " + reason
	}
	return r.code
}

// maxDiffLines is how many lines of difference an answer carries.
const maxDiffLines = 200

// maskedDiff lists what differs between two texts of a config, line by line,
// each with "- " (only in the first) or "+ " (only in the second). It is made
// of the masked settings the views show, so it holds no secret.
func maskedDiff(before, after []byte, dir string) []string {
	shown := func(data []byte) string {
		if len(strings.TrimSpace(string(data))) == 0 {
			return ""
		}
		// The view has no whole-file text, so the masked settings are written out
		// in a fixed order: the same file always gives the same lines.
		text, err := yaml.Marshal(config.View(data, dir).File)
		if err != nil || len(text) == 0 {
			return "(this text cannot be shown)"
		}
		return string(text)
	}
	return lineDiff(strings.Split(strings.TrimRight(shown(before), "\n"), "\n"), strings.Split(strings.TrimRight(shown(after), "\n"), "\n"), maxDiffLines)
}

// lineDiff is the lines that are in only one of a and b, in order, marked "- "
// and "+ ", at most limit of them. The lines both share at the start and the end
// are left out first.
func lineDiff(a, b []string, limit int) []string {
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	var out []string
	// shortcut: a longest common subsequence is made only for a middle part of up
	// to 4 million cells, and 4000 lines on a side; a larger one lists every line as changed. Use a Myers
	// diff if hand-edited configs of that size are ever served.
	if len(a) <= 4000 && len(b) <= 4000 && len(a)*len(b) <= 4_000_000 {
		// lcs[i][j] is the length of the common part of a[i:] and b[j:].
		lcs := make([][]int32, len(a)+1)
		for i := range lcs {
			lcs[i] = make([]int32, len(b)+1)
		}
		for i := len(a) - 1; i >= 0; i-- {
			for j := len(b) - 1; j >= 0; j-- {
				if a[i] == b[j] {
					lcs[i][j] = lcs[i+1][j+1] + 1
				} else {
					lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(a) || j < len(b) {
			switch {
			case i < len(a) && j < len(b) && a[i] == b[j]:
				i, j = i+1, j+1
			case j == len(b) || i < len(a) && lcs[i+1][j] >= lcs[i][j+1]:
				out = append(out, "- "+a[i])
				i++
			default:
				out = append(out, "+ "+b[j])
				j++
			}
		}
	} else {
		for _, line := range a {
			out = append(out, "- "+line)
		}
		for _, line := range b {
			out = append(out, "+ "+line)
		}
	}
	if len(out) > limit {
		more := len(out) - limit
		out = append(out[:limit], "... and "+strconv.Itoa(more)+" more lines")
	}
	return out
}
