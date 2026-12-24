package app

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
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
	closed    bool
	seq       int
	job       *ApplyJob
	// The hash of the config that the last Apply put in place, if it has not got
	// as far as running since. Only the job that runs uses it.
	unstarted string
	parent    context.Context
	// wg counts the job goroutines, which Close waits for.
	wg sync.WaitGroup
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

// isBusy tells whether a job runs.
func (s *jobState) isBusy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy
}

// occupied tells whether any job holds the slot, a replay too.
func (s *jobState) occupied() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy || s.replaying || s.closed
}

// close accepts no more jobs and returns when the one that runs has ended.
func (s *jobState) close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.wg.Wait()
}

// setParent makes ctx what a job's run lasts for: the program's, when the Host
// is run by RunProgram.
func (s *jobState) setParent(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.parent = ctx
}

// jobContext is what the run a job starts is to last for: the program's, as the
// Host was told of it, and else the Host's own lifetime, so a job never outlives
// the Host whether or not a run was ever up.
func (h *Host) jobContext() context.Context {
	h.jobs.mu.Lock()
	defer h.jobs.mu.Unlock()
	if h.jobs.parent == nil {
		return h.lifeCtx
	}
	return h.jobs.parent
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
	if end {
		// The status carries the job too, and says it runs until told it does not.
		h.publishStatus()
	}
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

// waitingInMemory is how many delayed sends the run holds, and how many messages
// that wait for a worker if it has no database: a restart loses both.
func (h *Host) waitingInMemory() int {
	if r := h.run(); r != nil && r.Queue != nil && r.Queue.State != nil {
		return r.Queue.State.WaitingDelayed() + r.Queue.unsaved()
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
	f := &h.files
	f.mu.Lock()
	defer f.mu.Unlock()
	running, _, gen := h.runningConfig()
	if h.jobs.occupied() {
		return refuse(http.StatusConflict, "busy", nil)
	}
	plan := jobPlan{kind: req.kind, running: running, overwrite: req.overwrite}
	changes := 0
	switch req.kind {
	case JobApply:
		h.load(running, gen)
		if reason, _ := f.refusal(); reason != "" {
			return refuse(http.StatusConflict, "readonly", map[string]any{"reason": reason + ": discard it to start again"})
		}
		if f.data == nil {
			return refuse(http.StatusNotFound, "no_draft", nil)
		}
		if req.rev != revOf(f.data) {
			return refuse(http.StatusConflict, "rev", map[string]any{"draft": h.draftView(running, gen)})
		}
		if !req.overwrite && changedOnDisk(core.ConfigFilePath, running) {
			disk, err := savedConfig()
			return refuse(http.StatusConflict, "file_changed", map[string]any{"diff": maskedDiff(running, disk, err != nil)})
		}
		plan.draft = slices.Clone(f.data)
		changes = len(config.Changes(running, f.data, f.table))
	case JobRestore:
		if !fileExists(h.previousPath()) {
			return refuse(http.StatusNotFound, "no_previous", nil)
		}
	}
	// What waits is the consent given here: what comes between now and the restart
	// is dropped with the rest, and the restart logs and reports how many (see
	// restart).
	if n := h.waitingInMemory(); n > 0 && !req.dropWaiting {
		return refuse(http.StatusConflict, "waiting", map[string]any{"count": n})
	}
	s := &h.jobs
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return refuse(http.StatusConflict, "busy", nil)
	}
	s.busy = true
	s.wg.Add(1)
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
	defer h.jobs.wg.Done()
	// A job that panics is a failed job, not a page that says "running" for good.
	defer func() {
		if r := recover(); r != nil {
			log.Error(core.Attention("the %s job stopped on an unexpected error: %v", plan.kind, r))
			if h.jobs.isBusy() {
				h.endJob(JobFailed, []string{"the job stopped on an unexpected error; the log has it"})
			}
		}
	}()
	var data []byte
	var notices []string
	var ok bool
	switch plan.kind {
	case JobApply:
		data, ok = h.applyFiles(plan)
	case JobRestore:
		data, ok = h.restoreFiles(plan)
	default:
		data, notices, ok = h.reloadFile(plan)
	}
	if !ok {
		return
	}
	h.restart(plan, data, notices)
	// The draft is read again for the config that runs now.
	h.publishDraft(h.currentDraft())
}

// fileReason says what went wrong with a file without naming it.
func fileReason(err error) string {
	var pathErr *fs.PathError
	var linkErr *os.LinkError
	switch {
	case errors.As(err, &pathErr):
		err = pathErr.Err
	case errors.As(err, &linkErr):
		err = linkErr.Err
	}
	return err.Error()
}

// replaceReason says in plain words why a file of the config folder could not be
// put in place, without naming a path. Whatever the cause, the write was atomic:
// the file and the running config are as they were.
func replaceReason(err error) string {
	switch text := strings.ToLower(fileReason(err)); {
	case errors.Is(err, core.ErrSymbolicLink):
		return "it is a symbolic link, which is not written through: make it a plain file"
	case errors.Is(err, syscall.EBUSY), errors.Is(err, syscall.EXDEV):
		return "it cannot be replaced where it is, as when only the file is mounted into a container: mount the folder that holds it instead"
	case strings.Contains(text, "used by another process"), strings.Contains(text, "sharing violation"):
		return "another program has it open: close it there and try again"
	case errors.Is(err, syscall.EROFS):
		return "the folder is read-only"
	case errors.Is(err, fs.ErrPermission):
		return "the folder cannot be written by this program"
	}
	return fileReason(err)
}

// isWindows tells where a file that another program has open answers access
// denied; a test sets it.
var isWindows = runtime.GOOS == "windows"

// replaceFailure is why config.yaml could not be replaced, as a sentence for
// the job. Access denied has two causes that are told apart by trying to write
// in the folder: where that works, the file itself is held, as an editor or an
// antivirus program holds it on Windows; where it does not, the folder is the
// trouble. verb is what the person pressed, and lost that config.previous.yaml
// was replaced already and could not be put back.
func replaceFailure(err error, verb string, lost bool) string {
	line := "config.yaml cannot be replaced: " + replaceReason(err)
	unchanged := "; nothing was changed"
	if errors.Is(err, fs.ErrPermission) && isWindows && writeProbe(filepath.Dir(core.ConfigFilePath)) == nil {
		line, unchanged = "config.yaml may be open in another program. Close it there and "+verb+" again.", " Nothing was changed."
	}
	if lost {
		return strings.TrimSuffix(line, ".") + ". config.previous.yaml could not be put back as it was: it now holds the same as config.yaml."
	}
	return line + unchanged
}

// diskLock is held for writing across every change to config.yaml,
// config.draft.yaml and config.previous.yaml, and for reading across every read
// of them, so that a replace of one never meets an open handle of the program's
// own, which Windows refuses it for. The paths are the process's own, so there is
// one lock. The order is: the draft's lock first, this one second.
var diskLock sync.RWMutex

// fileExists tells whether a file of the config folder is there.
func fileExists(path string) bool {
	diskLock.RLock()
	defer diskLock.RUnlock()
	return exists(path)
}

// readConfigFile reads a file of the config folder; one that is not there is
// not an error. The caller holds diskLock, but for replaceWasCut.
func readConfigFile(path string) (data []byte, existed bool, err error) {
	data, err = os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return data, err == nil, err
}

// preparedFile is a core.Prepared, or what a test has in its place.
type preparedFile interface {
	Commit() error
	Discard()
}

// prepareFile writes the previous config and prepareReplace the config itself,
// which keeps the access of the file it replaces; a test replaces both to make a
// write fail.
var (
	prepareFile    = func(path string, data []byte) (preparedFile, error) { return core.Prepare(path, data) }
	prepareReplace = func(path string, data []byte) (preparedFile, error) { return core.PrepareReplace(path, data) }
)

// putBack undoes the write of config.previous.yaml: the file as it was, or none.
// The caller holds diskLock.
func putBack(path string, old []byte, existed bool) (err error) {
	if existed {
		var file preparedFile
		if file, err = prepareFile(path, old); err == nil {
			err = file.Commit()
		}
	} else {
		err = removeFile(path)
	}
	if err != nil {
		log.Error(core.Attention("config.previous.yaml could not be put back as it was: %v", err))
	}
	return err
}

// envName finds the names of the variables a config text refers to.
var envName = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)`)

// hideEnvironment replaces, in lines that were made of a config's text, what a
// variable it names holds with the reference. The longest value goes first, so
// that a value that is part of a longer one cannot be replaced first and leave
// the rest of the longer one showing.
//
// Decision, not a shortcut: a value of fewer than 4 characters is left alone,
// because it would turn up in ordinary words of nearly every line and the lines
// would be unreadable; a value that short is no secret worth a line's meaning.
// A value that was changed on its way (cut, case folded) is not found either.
// Only the lines of a start that failed (a port that cannot be bound, a database that
// cannot be opened) go through this: the lines of a CHECK come from CheckDraftBytes.
func hideEnvironment(data []byte, lines []string) []string {
	type variable struct{ name, value string }
	var vars []variable
	for _, m := range envName.FindAllSubmatch(data, -1) {
		name := string(m[1])
		if value := os.Getenv(name); len(value) >= 4 && !slices.ContainsFunc(vars, func(v variable) bool { return v.name == name }) {
			vars = append(vars, variable{name, value})
		}
	}
	slices.SortStableFunc(vars, func(a, b variable) int { return len(b.value) - len(a.value) })
	out := slices.Clone(lines)
	for _, v := range vars {
		for i := range out {
			out[i] = strings.ReplaceAll(out[i], v.value, "${"+v.name+"}")
		}
	}
	return out
}

// applyFiles is stages 1 to 3 of Apply. It returns the config to start, and
// whether to go on. Whatever fails before stage 3 has written leaves the files as
// they were; a failure at stage 3 puts back what stage 2 wrote.
func (h *Host) applyFiles(plan jobPlan) ([]byte, bool) {
	if lines, exit := CheckDraftBytes(plan.draft, filepath.Dir(core.ConfigFilePath), filepath.Base(h.draftPath())); exit != 0 {
		h.endJob(JobCheckFailed, lines)
		return nil, false
	}
	h.stage(2)
	if failure := h.replaceConfig(plan, plan.draft); failure != "" {
		h.endJob(JobFailed, []string{failure})
		return nil, false
	}
	h.dropDraft()
	h.publishDraft(nil)
	return plan.draft, true
}

// dropDraft forgets the draft, which is the config now, and removes its file.
// The locks are released by defer, so that a panic leaves no draft route stuck.
// A file that cannot be removed is read again at the next load, which finds
// nothing in it that is not running.
func (h *Host) dropDraft() {
	f := &h.files
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := removeDraftFile(h.draftPath()); err != nil {
		log.Warn(core.Attention("the draft file could not be removed: %v", err))
	}
	f.data, f.table, f.changed = nil, nil, false
}

// replaceConfig is stages 2 and 3 of Apply and Restore: what is on disk becomes
// config.previous.yaml and data becomes config.yaml, with the files locked
// throughout. Both are written in full before the first takes its place, so a
// disk that is full changes neither. What is on disk now is read again: a hand
// edit since the page last looked is kept in it, not lost. It returns why it
// failed, empty when it did not.
func (h *Host) replaceConfig(plan jobPlan, data []byte) string {
	path, prev := core.ConfigFilePath, h.previousPath()
	diskLock.Lock()
	defer diskLock.Unlock()
	disk, existed, err := readConfigFile(path)
	if err != nil {
		return "config.yaml cannot be read: " + fileReason(err)
	}
	// shortcut: a hand edit made between this read and the replace below is not
	// seen; the window is a few milliseconds and the previous file holds what was read.
	if plan.kind == JobApply && !plan.overwrite && existed && revOf(disk) != revOf(plan.running) {
		return "config.yaml was changed outside the interface just now, so nothing was changed: load the file on disk, or apply anyway"
	}
	if !existed {
		// Removed by hand, or never there and so empty.
		disk = plan.running
	}
	old, hadPrev, err := readConfigFile(prev)
	if err != nil {
		return "config.previous.yaml cannot be read: " + fileReason(err)
	}
	// A config that an Apply put there and that never ran does not push out the
	// one before it, which did.
	keep := plan.kind == JobApply && hadPrev && revOf(disk) == h.jobs.unstarted
	var previous preparedFile
	if !keep {
		if previous, err = prepareFile(prev, disk); err != nil {
			return "config.previous.yaml cannot be written: " + replaceReason(err)
		}
	}
	next, err := prepareReplace(path, data)
	if err != nil {
		if !keep {
			previous.Discard()
		}
		h.stage(3)
		return replaceFailure(err, plan.kind, false)
	}
	if !keep {
		if err := previous.Commit(); err != nil {
			next.Discard()
			return "config.previous.yaml cannot be written: " + replaceReason(err)
		}
	}
	h.stage(3)
	if err := next.Commit(); err != nil {
		return replaceFailure(err, plan.kind, !keep && putBack(prev, old, hadPrev) != nil)
	}
	return ""
}

// readPrevious is readConfigFile with the files locked for reading.
func readPrevious(path string) (data []byte, existed bool, err error) {
	diskLock.RLock()
	defer diskLock.RUnlock()
	return readConfigFile(path)
}

// restoreFiles is stages 1 to 3 of Restore: the previous config and the config
// change places, so that a Restore can itself be undone.
func (h *Host) restoreFiles(plan jobPlan) ([]byte, bool) {
	prev := h.previousPath()
	before, existed, err := readPrevious(prev)
	if err != nil || !existed {
		h.endJob(JobFailed, []string{"config.previous.yaml cannot be read"})
		return nil, false
	}
	if lines, exit := CheckDraftBytes(before, filepath.Dir(core.ConfigFilePath), filepath.Base(prev)); exit != 0 {
		h.endJob(JobCheckFailed, lines)
		return nil, false
	}
	h.stage(2)
	if failure := h.replaceConfig(plan, before); failure != "" {
		h.endJob(JobFailed, []string{failure})
		return nil, false
	}
	return before, true
}

// readLocked is config.ReadFile with the files locked for reading.
func readLocked(path string, emptyIfMissing bool) (data []byte, notices []string, err error) {
	diskLock.RLock()
	defer diskLock.RUnlock()
	return config.ReadFile(path, emptyIfMissing)
}

// reloadFile is stage 1 of Reload: the file as it is on disk, checked. It
// writes nothing. A file that is gone is no reason to stop what runs; without
// a config so far, there was none to begin with.
func (h *Host) reloadFile(plan jobPlan) (data []byte, notices []string, ok bool) {
	dir, path := filepath.Dir(core.ConfigFilePath), core.ConfigFilePath
	data, notices, err := readLocked(path, len(plan.running) == 0)
	name := filepath.Base(path)
	// A restart logs the notices as they are; here none is coming. Who sent a
	// SIGHUP sees only the log, so it says why too, in the words of the page,
	// which hold no value of the environment.
	refuse := func(lines ...string) {
		for _, notice := range notices {
			log.Warn(core.Attention("%s", notice))
		}
		for _, line := range errorLines(lines) {
			log.Warn(core.Attention("the config was not reloaded: %s", strings.TrimPrefix(line, "error: ")))
		}
		h.endJob(JobCheckFailed, append(prefixed("warning: ", statusNotices(path, notices)), lines...))
	}
	if err != nil {
		refuse(readFailure(path, err))
		return nil, nil, false
	}
	if lines, exit := CheckDraftBytes(data, dir, name); exit != 0 {
		refuse(lines...)
		return nil, nil, false
	}
	return data, notices, true
}

// statusNotices are the notices of reading the config at path as a session is
// told them, at a start and at a Reload alike: the log, which is the operator's,
// has them as they are. The one that names the path is told by the file's name; one
// that holds no path is kept.
func statusNotices(path string, notices []string) []string {
	out := make([]string, 0, len(notices))
	for _, notice := range notices {
		if notice == config.MissingNotice(path) {
			notice = filepath.Base(path) + " was not found: starting with an empty config"
		}
		out = append(out, notice)
	}
	return out
}

// readFailure is the line a session is told when the config at path cannot be
// read, at a start and at a Reload alike.
func readFailure(path string, err error) string {
	return "error: " + filepath.Base(path) + " cannot be read: " + fileReason(err)
}

// restart is stage 4: the Run is stopped and another is started on data, with
// nothing able to come between the two. A start that fails leaves no Run, with
// the new config in place, for Restore.
func (h *Host) restart(plan jobPlan, data []byte, notices []string) {
	h.stage(4)
	parent := h.jobContext()
	// The count at acceptance was the consent: what is waiting now, sends that
	// were queued since included, is dropped like everything else in flight.
	stopped, err := h.Restart(parent, data, filepath.Dir(core.ConfigFilePath), core.ConfigFilePath, notices...)
	if stopped.Delayed > 0 {
		log.Warn(core.Attention("%d messages that were waiting out a send delay were dropped by the restart", stopped.Delayed))
	}
	switch rev := revOf(data); {
	case err == nil && rev == h.jobs.unstarted:
		h.jobs.unstarted = ""
	case err != nil && plan.kind == JobApply:
		h.jobs.unstarted = rev
	}
	switch {
	case err != nil && (parent.Err() != nil || h.lifeCtx.Err() != nil):
		h.endJob(JobFailed, []string{"the program is stopping"})
	case err != nil:
		_, lines := h.State()
		if len(lines) == 0 {
			lines = checkErrorLines(err)
		}
		h.endJob(JobFailed, append(hideEnvironment(data, lines), stopped.lines()...))
	case parent.Err() != nil || h.lifeCtx.Err() != nil:
		// The program was told to stop while the Run came up; it has no use for it.
		h.Stop()
		h.endJob(JobFailed, []string{"the program is stopping"})
	default:
		since := h.runStartedAt().UTC()
		h.updateJob(func(j *ApplyJob) { j.State, j.Lines, j.RunningSince = JobDone, stopped.lines(), &since }, true)
	}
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

// cannotShow stands for a text that has no masked form to show.
const cannotShow = "(this text cannot be shown)"

// shownLines are the lines of the masked text of a config, none for an empty one.
// unreadable is a file that could not be read, which is not an empty one.
func shownLines(data []byte, unreadable bool) []string {
	text := cannotShow
	switch {
	case unreadable:
	case len(strings.TrimSpace(string(data))) == 0:
		return nil
	default:
		if masked := config.MaskedText(data); masked != "" {
			text = masked
		}
	}
	return strings.Split(strings.TrimRight(text, "\n"), "\n")
}

// maskedDiff lists what differs between two texts of a config, line by line,
// each with "- " (only in the first) or "+ " (only in the second). It is made
// of the masked texts the views show, so it holds no secret. after that could
// not be read is told as a text that cannot be shown. The list is never nil, and
// it is not empty when the bytes differ: a change to a value the views hide is
// said to be one.
func maskedDiff(before, after []byte, afterUnreadable bool) []string {
	diff := lineDiff(shownLines(before, false), shownLines(after, afterUnreadable), maxDiffLines)
	if len(diff) == 0 && (afterUnreadable || !bytes.Equal(before, after)) {
		return []string{"+ (only hidden values changed)"}
	}
	return diff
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
	out := []string{}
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
