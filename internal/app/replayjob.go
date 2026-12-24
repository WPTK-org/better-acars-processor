package app

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// A replay runs the recording through the running config and the draft, each in
// a child of this program (replaychild.go), and compares what they do. The
// preview does the same over the raw-line ring, for the draft alone, and
// attaches what the draft does to the records. Neither touches this process's
// config, database or counters.
//
// A replay takes the Host's one job slot (jobState.replaying), so it answers 409
// busy to a second replay and to Apply, Restore and Reload, which answer it too
// while a replay runs. The draft routes do not wait for it: a replay works on the
// two configs it was started with, and an edit of the draft only makes its
// result stale (the result's draftRev no longer matches). The preview is not a
// job: it never makes anything busy, a replay or a newer draft cancels it, and
// it does not run while a replay does.
//
// What the children print is data: it is read in lines of a limited size,
// checked, and kept for the page. Nothing of a recorded line, or of what a
// child says, is logged or put in an error; the errors are fixed sentences.

// States of a replay job.
const (
	ReplayRunning = "running"
	ReplayDone    = "done"
	ReplayStopped = "stopped"
	ReplayFailed  = "failed"
)

// The rows a result keeps: those the draft changes, and some of the others.
const maxSameRows = 200

// maxChangedRows is how many of the rows the draft changes are kept; the rest are
// counted. A variable so that a test need not change five thousand.
var maxChangedRows = 5000

// How long the preview waits after the last write to the draft, and the least
// time between two runs of it.
const (
	previewDebounce = 2 * time.Second
	previewGap      = 10 * time.Second
	// Events about a replay's progress, at most this often.
	replayEventEvery = 250 * time.Millisecond
)

// ReplayJob is a replay as the page is shown it. The names are part of the HTTP
// API (and of the status and the replay event).
type ReplayJob struct {
	ID        string         `json:"id"`
	State     string         `json:"state"`
	Done      ReplayProgress `json:"done"`
	Total     int            `json:"total"`
	StartedAt time.Time      `json:"startedAt"`
	Error     *string        `json:"error"`
}

// ReplayProgress is how many lines each child has run.
type ReplayProgress struct {
	Running int `json:"running"`
	Draft   int `json:"draft"`
}

// ReplaySource says what was replayed.
type ReplaySource struct {
	Name   string     `json:"name"`
	Lines  int        `json:"lines"`
	From   *time.Time `json:"from"`
	To     *time.Time `json:"to"`
	Capped bool       `json:"capped"`
	// Unnumbered is how many lines of the recording were left out because their
	// numbers could not be told: a segment with more lines than numbers.
	Unnumbered int `json:"unnumbered,omitempty"`
}

// ReplayResult is the outcome of the last replay that finished. The names are
// part of the HTTP API.
type ReplayResult struct {
	Source     ReplaySource `json:"source"`
	RanAt      time.Time    `json:"ranAt"`
	RunningRev string       `json:"runningRev"`
	DraftRev   string       `json:"draftRev"`
	// Stale is set when the running config or the draft is no longer the one
	// that was replayed. It is worked out when the result is read.
	Stale    bool    `json:"stale"`
	Running  Totals  `json:"running"`
	Draft    *Totals `json:"draft"`
	Newly    int     `json:"newly"`
	Nolonger int     `json:"nolonger"`
	Same     int     `json:"same"`
}

// PreviewStatus is the preview of the draft as the status shows it.
type PreviewStatus struct {
	DraftRev string    `json:"draftRev"`
	RanAt    time.Time `json:"ranAt"`
	State    string    `json:"state"`
	Reason   *string   `json:"reason"`
}

// replayState is the Host's replay and preview.
type replayState struct {
	mu     sync.Mutex
	seq    int
	job    *ReplayJob
	result *ReplayResult
	// The rows of the result, in the order of their lines.
	rows []Record
	// Ends the job that runs, and is closed when it has.
	cancel context.CancelFunc
	ended  chan struct{}
	// Every goroutine of a job or a preview, which Close waits for.
	wg sync.WaitGroup
	// Said once a replay has begun: the last event of a replay is always sent.
	lastEvent time.Time

	// How the children are started, and the limits: what a test changes.
	exe          string
	args         []string
	replayLimit  time.Duration
	previewLimit time.Duration
	// Called with each child before it starts, and after it with a channel that
	// closes when it has ended.
	beforeStart func(cmd *exec.Cmd)
	// afterFinal is called by a test between setting the end of a job and telling
	// the streams.
	afterFinal func()
	// afterStart is called by a test with the job once the start has told the
	// streams and let go of the locks, before the run begins.
	afterStart func(job *ReplayJob)
	started    func(cmd *exec.Cmd, exited <-chan struct{})
}

// previewState is the preview of the draft: what it waits for and what it knew
// of the draft last.
type previewState struct {
	mu     sync.Mutex
	timer  *time.Timer
	gen    int
	cancel context.CancelFunc
	status *PreviewStatus
	// When the latest run began.
	lastStart time.Time
	// Set when the Host closes: a write after that, one a replay's end makes
	// for instance, starts no timer that Close would then wait for.
	closed bool
	// What a test changes.
	debounce, gap time.Duration
	// How many children it has started.
	children atomic.Int64
}

// refusal helpers shared by the replay routes.
func (h *Host) replayRefuse(status int, code string, extra map[string]any) (ReplayJob, *jobRefusal) {
	return ReplayJob{}, &jobRefusal{status, code, extra}
}

// replayStatus is the latest job for the status, null while there has been none.
func (h *Host) replayStatus() any {
	h.replay.mu.Lock()
	defer h.replay.mu.Unlock()
	if h.replay.job == nil {
		return nil
	}
	job := *h.replay.job
	return &job
}

// previewStatus is the preview for the status, null while there is none.
func (h *Host) previewStatus() any {
	h.preview.mu.Lock()
	defer h.preview.mu.Unlock()
	if h.preview.status == nil {
		return nil
	}
	status := *h.preview.status
	return &status
}

// replayInputs are the two configs a replay compares, with their step ids and
// revisions, as they were when it began. The draft is nil when there is none.
type replayInputs struct {
	dir        string
	running    []byte
	runningIDs []string
	runningRev string
	draft      []byte
	draftIDs   []string
	draftRev   string
}

// stepCount is how many steps the text of a config has.
func stepCount(data []byte) int { return len(config.StepNodes(data)) }

// inputsLocked reads the configs, the running one being running with revision
// rev. The caller holds the draft's lock.
func (h *Host) inputsLocked(running []byte, rev string, gen uint64) replayInputs {
	h.load(running, gen)
	in := replayInputs{dir: filepath.Dir(core.ConfigFilePath), running: running, runningRev: rev, runningIDs: StepIDs(stepCount(running))}
	if f := &h.files; f.data != nil {
		in.draft, in.draftRev = slices.Clone(f.data), revOf(f.data)
		in.draftIDs = StepIDs(stepCount(f.data))
		// The identity of each step: a moved step keeps its id, so the two
		// sides' totals line up.
		if f.table != nil && len(f.table.Steps) == len(in.draftIDs) {
			for i, e := range f.table.Steps {
				in.draftIDs[i] = e.ID
			}
		}
	}
	return in
}

// currentRevs are the revisions of the running config and the draft now: the
// draft's is empty when there is none.
func (h *Host) currentRevs() (running, draft string) {
	data, rev, gen := h.runningConfig()
	f := &h.files
	f.mu.Lock()
	defer f.mu.Unlock()
	in := h.inputsLocked(data, rev, gen)
	return in.runningRev, in.draftRev
}

// startReplay accepts a replay and starts it, or says why not. The draft's lock
// is held from reading the configs to taking the job slot, so the draft cannot
// change in between.
func (h *Host) startReplay(rng recRange) (ReplayJob, *jobRefusal) {
	dir := h.recordingDir()
	if !hasRecording(dir) {
		return h.replayRefuse(http.StatusNotFound, "no_recording", nil)
	}
	data, rev, gen := h.runningConfig()
	f := &h.files
	f.mu.Lock()
	in := h.inputsLocked(data, rev, gen)
	s := &h.jobs
	r := &h.replay
	limit := r.replayLimit
	if limit == 0 {
		limit = replayLimit
	}
	parent := h.jobContext()
	s.mu.Lock()
	// A Host that is closing starts nothing its Close would not wait for.
	if s.busy || s.replaying || s.closed {
		s.mu.Unlock()
		f.mu.Unlock()
		return h.replayRefuse(http.StatusConflict, "busy", nil)
	}
	s.replaying = true
	ctx, cancel := context.WithTimeout(parent, limit)
	// The job is known to stopJobs from the moment it holds the slot.
	r.mu.Lock()
	r.seq++
	job := &ReplayJob{ID: "p" + strconv.Itoa(r.seq), State: ReplayRunning, StartedAt: timeNow().UTC()}
	r.job = job
	r.cancel, r.ended = cancel, make(chan struct{})
	ended := r.ended
	snapshot := *job
	r.lastEvent = time.Time{}
	r.wg.Add(1)
	// Told while the lock is held, as setReplay does: the first line of the run
	// cannot tell the streams before this, and be followed by it.
	h.PublishEvent(EventReplay, map[string]any{"replay": snapshot})
	r.mu.Unlock()
	s.mu.Unlock()
	f.mu.Unlock()
	if r.afterStart != nil {
		r.afterStart(job)
	}
	// A preview in progress gives way.
	h.cancelPreview()
	go func() {
		defer r.wg.Done()
		defer close(ended)
		h.runReplay(ctx, cancel, job, in, dir, rng)
	}()
	return snapshot, nil
}

// stopReplay ends the replay that runs, and reports whether there was one. It
// returns when the children have ended.
func (h *Host) stopReplay() bool {
	r := &h.replay
	r.mu.Lock()
	cancel, ended, running := r.cancel, r.ended, r.job != nil && r.job.State == ReplayRunning
	r.mu.Unlock()
	if !running || cancel == nil {
		return false
	}
	cancel()
	<-ended
	return true
}

// stopJobs ends the replay and the preview, for a Host that is closing.
func (h *Host) stopJobs() {
	h.jobs.mu.Lock()
	h.jobs.closed = true
	h.jobs.mu.Unlock()
	h.stopReplay()
	h.preview.mu.Lock()
	h.preview.closed = true
	h.preview.mu.Unlock()
	h.cancelPreview()
	h.replay.wg.Wait()
}

// setReplay changes job, the one a run owns, and tells the open streams, at most
// four times a second unless it is the end. A run whose job a newer replay has
// replaced changes its own and says nothing: the streams show the newer.
func (h *Host) setReplay(job *ReplayJob, change func(*ReplayJob), final bool) {
	r := &h.replay
	r.mu.Lock()
	change(job)
	snapshot := *job
	r.mu.Unlock()
	if final && r.afterFinal != nil {
		r.afterFinal()
	}
	// Whether the job is still the current one is settled where the event is sent:
	// a replay that started since says what it says first, and this one's end is
	// not sent after it. The hub never waits, so the lock is held across it.
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.job == job && (final || time.Since(r.lastEvent) >= replayEventEvery) {
		r.lastEvent = time.Now()
		h.PublishEvent(EventReplay, map[string]any{"replay": snapshot})
	}
}

// releaseReplay gives the job slot back.
func (h *Host) releaseReplay() {
	h.jobs.mu.Lock()
	h.jobs.replaying = false
	h.jobs.mu.Unlock()
}

// replayChild is one child process and what it has said.
type replayChild struct {
	cmd    *exec.Cmd
	header childHeader
	stdin  io.WriteCloser
	rows   chan childRow
	exited chan struct{}
	// How many lines it has run.
	progress atomic.Int64
	// Set before rows is closed: the totals, or the word it failed with.
	totals *Totals
	failed string
	// Set when it said something it should not, or died without saying.
	broken bool
	waited error
}

// childRow is what a child said of one line: its row, or nil when the line made
// none (dropped at intake, not a message, or merged into a longer copy).
type childRow struct {
	seq int64
	rec *Record
}

// childPath is the program this one runs as a child: its own file, from the
// system, and never a path a request can name.
func (h *Host) childPath() (string, []string, error) {
	args := h.replay.args
	if args == nil {
		args = []string{ChildArg}
	}
	if h.replay.exe != "" {
		return h.replay.exe, args, nil
	}
	exe, err := os.Executable()
	return exe, args, err
}

// startChild starts a child on the config in header. ctx ends it. Nothing is
// written to it yet: feedChildren does that.
func (h *Host) startChild(ctx context.Context, header childHeader) (*replayChild, error) {
	exe, args, err := h.childPath()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, exe, args...) //nolint:gosec // this program's own file, from os.Executable
	cmd.Env = childEnvironment(header.Config)
	// Standard error is the null device and no other file is passed on.
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if hook := h.replay.beforeStart; hook != nil {
		hook(cmd)
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &replayChild{cmd: cmd, header: header, stdin: stdin, rows: make(chan childRow, 256), exited: make(chan struct{})}
	if hook := h.replay.started; hook != nil {
		hook(cmd, c.exited)
	}
	go c.read(ctx, stdout, header)
	return c, nil
}

// fanout writes to the input of each child that still takes it: a child whose
// input fails has ended, and says so itself.
type fanout struct {
	children []*replayChild
	gone     []bool
}

func (f *fanout) Write(p []byte) (int, error) {
	alive := 0
	for i, c := range f.children {
		if f.gone[i] {
			continue
		}
		if _, err := c.stdin.Write(p); err != nil {
			f.gone[i] = true
			continue
		}
		alive++
	}
	if alive == 0 {
		return 0, errors.New("no helper takes input")
	}
	return len(p), nil
}

// feedChildren writes each child its header, then the bundle that feed makes,
// which is read once whatever the number of children, and ends their input. A
// child can run no faster than the slowest, so none gets far ahead of the
// others.
func feedChildren(feed func(w io.Writer) error, children ...*replayChild) (err error) {
	w := &fanout{children: children, gone: make([]bool, len(children))}
	defer func() {
		for _, c := range children {
			_ = c.stdin.Close()
			if err != nil {
				// The child sees its input end early and says so; a kill is as good.
				_ = c.cmd.Process.Kill()
			}
		}
	}()
	for i, c := range children {
		data, merr := json.Marshal(c.header)
		if merr != nil {
			return merr
		}
		if _, werr := c.stdin.Write(append(data, '\n')); werr != nil {
			w.gone[i] = true
		}
	}
	return feed(w)
}

// read reads what the child prints, checks each line and passes on the rows. It
// ends with the child.
func (c *replayChild) read(ctx context.Context, stdout io.Reader, header childHeader) {
	defer close(c.exited)
	defer close(c.rows)
	r := bufio.NewReaderSize(stdout, 64<<10)
	rows := 0
	for {
		line, err := readLine(r, maxChildLine)
		if err != nil {
			// A line that is too long, or half of one, is not what a child says.
			if !errors.Is(err, io.EOF) {
				c.broken = true
			}
			break
		}
		var out childOut
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if dec.Decode(&out) != nil || dec.More() {
			c.broken = true
			break
		}
		switch {
		case out.Progress != nil:
			c.progress.Store(int64(max(0, min(*out.Progress, header.Lines))))
		case out.Row != nil, out.Seen != nil:
			rows++
			row := childRow{rec: out.Row}
			switch {
			case rows > header.Lines:
				c.broken = true
			case out.Row != nil && validRow(out.Row):
				row.seq = out.Row.Seq
			case out.Seen != nil && *out.Seen > 0:
				row.seq = *out.Seen
			default:
				c.broken = true
			}
			if !c.broken {
				select {
				case c.rows <- row:
				case <-ctx.Done():
					c.broken = true
				}
			}
		case out.Totals != nil:
			if !validTotals(out.Totals, header) {
				c.broken = true
			} else {
				c.totals = out.Totals
			}
		case out.Failed != "":
			c.failed = out.Failed
		default:
			c.broken = true
		}
		if c.broken {
			break
		}
	}
	if c.broken {
		_ = c.cmd.Process.Kill()
	}
	// What is left is read and thrown away, so that the child can end.
	_, _ = io.Copy(io.Discard, io.LimitReader(stdout, 1<<30))
	c.waited = c.cmd.Wait()
}

var rowIDForm = regexp.MustCompile(`^r[0-9]{1,18}$`)

// validRow is whether a row is one a child could have made.
func validRow(r *Record) bool {
	return r.Seq > 0 && rowIDForm.MatchString(r.ID) && len(r.Trace) <= 5000
}

// The longest a name in totals is: a receiver's, or the reason for a drop.
const maxTotalsName = 200

// validTotals is whether totals are ones a child could have made for the steps
// and lines of header: every count is of lines it was sent, and every step is
// one of the config's.
func validTotals(t *Totals, header childHeader) bool {
	ids := header.StepIDs
	count := func(n int) bool { return n >= 0 && n <= header.Lines }
	if len(t.Intake) > 1000 || len(t.WouldSend) > 1000 || len(t.AnnotatorSkipped) > len(ids) ||
		len(t.Filtered) > len(ids) || len(t.NotChecked) > len(ids) {
		return false
	}
	for _, n := range []int{t.Read, t.Skipped, t.IntakeTotal, t.FilteredTotal, t.Finished, t.WouldSendTotal} {
		if !count(n) {
			return false
		}
	}
	if math.IsNaN(t.Seconds) || math.IsInf(t.Seconds, 0) || t.Seconds < 0 {
		return false
	}
	for _, c := range t.Intake {
		if !count(int(min(c.Count, uint64(header.Lines+1)))) || len(c.Reason) > maxTotalsName { // #nosec G115 -- bounded by the line count
			return false
		}
	}
	for _, m := range []map[string]int{t.Filtered, t.NotChecked} {
		for id, n := range m {
			if !slices.Contains(ids, id) || !count(n) {
				return false
			}
		}
	}
	for _, id := range t.AnnotatorSkipped {
		if !slices.Contains(ids, id) {
			return false
		}
	}
	for name, n := range t.WouldSend {
		if len(name) > maxTotalsName || !count(n) {
			return false
		}
	}
	return true
}

// childError is a sentence for a child that did not give its totals, from what
// is known of why. It is never made of what the child said.
func childError(c *replayChild, which string) string {
	switch {
	case c.failed == failConfig:
		return "the " + which + " config does not pass the check"
	case c.failed == failHeader, c.failed == failInput:
		return "the replay helper could not read what it was sent"
	case c.failed != "":
		return "the replay helper could not start"
	}
	return "the replay helper ended without an answer"
}

// pair is the two sides of one line, as the two children said it. A side that is
// done with a nil record made no row for the line.
type pair struct {
	running, draft         *Record
	runningDone, draftDone bool
}

// The most lines one child may be heard from before the other is: the two are
// fed together, so a gap this wide is a child that is stuck, not one that is slow.
const maxPending = 50_000

// replayRun is what a replay collects as the children answer.
type replayRun struct {
	hasDraft bool
	rows     []Record
	// How many rows of each kind are kept.
	changed, same            int
	newly, nolonger, sameAll int
}

// finish counts a line both configs have answered and keeps its row.
func (rr *replayRun) finish(p pair) {
	var rec Record
	var draft DraftSide
	switch {
	case p.running != nil:
		rec = *p.running
	case p.draft != nil:
		// The running config dropped it at intake, which no record shows.
		rec = *p.draft
		rec.Outcome, rec.Trace = droppedOutcome(), []core.TraceRow{}
	default:
		// Neither config gave it to its steps.
		return
	}
	if rr.hasDraft {
		if p.draft != nil {
			draft = DraftSide{Outcome: p.draft.Outcome, Trace: p.draft.Trace}
		} else {
			draft = DraftSide{Outcome: droppedOutcome(), Trace: []core.TraceRow{}}
		}
		rec.Draft = &draft
		rec.Change = changeOf(DraftSide{rec.Outcome, rec.Trace}, draft)
	} else {
		rec.Change = ChangeSame
	}
	switch rec.Change {
	case ChangeNewly:
		rr.newly++
	case ChangeNoLonger:
		rr.nolonger++
	default:
		rr.sameAll++
	}
	changed := rec.Change != ChangeSame
	if changed && rr.changed < maxChangedRows {
		rr.changed++
	} else if !changed && rr.same < maxSameRows {
		rr.same++
	} else {
		return
	}
	rr.rows = append(rr.rows, rec)
}

// droppedOutcome stands for a message one config never gave to its steps.
func droppedOutcome() core.Outcome {
	return core.Outcome{State: core.StateFiltered, Option: "intake", Detail: "dropped before the steps"}
}

// runReplay does a replay and records how it ended.
func (h *Host) runReplay(ctx context.Context, cancel context.CancelFunc, job *ReplayJob, in replayInputs, dir string, rng recRange) {
	defer cancel()
	// The slot is free before anyone is told the replay has ended, as Apply's is.
	release := sync.OnceFunc(h.releaseReplay)
	defer func() {
		release()
		// What the preview showed was cleared when the replay began.
		if _, draft := h.currentRevs(); draft != "" {
			h.draftChanged(draft)
		}
	}()
	end := func(state, why string) {
		release()
		h.setReplay(job, func(j *ReplayJob) {
			j.State = state
			if why != "" {
				j.Error = &why
			}
		}, true)
	}
	plan, err := planRecording(ctx, dir, rng)
	if err != nil || plan.want == 0 {
		switch {
		case ctx.Err() != nil:
			end(h.endState(ctx), h.endReason(ctx))
		case err != nil:
			end(ReplayFailed, "the recording cannot be read")
		default:
			end(ReplayFailed, "no line of the recording is in that range")
		}
		return
	}
	h.setReplay(job, func(j *ReplayJob) { j.Total = plan.want }, false)

	type side struct {
		child *replayChild
		which string
	}
	var sides []side
	start := func(config []byte, ids []string, which string) bool {
		header := childHeader{Config: config, Dir: in.dir, Mode: ModeReplay, StepIDs: ids, Lines: plan.want}
		c, err := h.startChild(ctx, h.withWatchdog(header))
		if err != nil {
			return false
		}
		sides = append(sides, side{c, which})
		return true
	}
	ok := start(in.running, in.runningIDs, "running")
	if ok && in.draft != nil {
		ok = start(in.draft, in.draftIDs, "draft")
	}
	if !ok {
		cancel()
		for _, s := range sides {
			<-s.child.exited
		}
		end(ReplayFailed, "the replay helper could not start")
		return
	}
	running := sides[0].child
	var draft *replayChild
	children := []*replayChild{running}
	if len(sides) > 1 {
		draft = sides[1].child
		children = append(children, draft)
	}
	// The recording is read once, for both.
	fed := make(chan error, 1)
	go func() { fed <- feedChildren(func(w io.Writer) error { return plan.feed(ctx, w) }, children...) }()

	// Progress goes out while the children work.
	stop := make(chan struct{})
	var ticker sync.WaitGroup
	ticker.Go(func() {
		t := time.NewTicker(replayEventEvery)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				h.setReplay(job, func(j *ReplayJob) {
					j.Done.Running = int(running.progress.Load())
					if draft != nil {
						j.Done.Draft = int(draft.progress.Load())
					}
				}, false)
			}
		}
	})

	rr := &replayRun{hasDraft: draft != nil}
	pending := map[int64]*pair{}
	runCh, draftCh := running.rows, (<-chan childRow)(nil)
	if draft != nil {
		draftCh = draft.rows
	}
	// The first child to end without its totals, which ends the other too.
	var failed *side
	var tooFar bool
	take := func(row childRow, isDraft bool) {
		if draft == nil {
			if row.rec != nil {
				rr.finish(pair{running: row.rec, runningDone: true})
			}
			return
		}
		p := pending[row.seq]
		if p == nil {
			p = &pair{}
			pending[row.seq] = p
		}
		if isDraft {
			p.draft, p.draftDone = row.rec, true
		} else {
			p.running, p.runningDone = row.rec, true
		}
		if p.runningDone && p.draftDone {
			delete(pending, row.seq)
			rr.finish(*p)
		} else if len(pending) > maxPending && !tooFar {
			tooFar = true
			cancel()
		}
	}
	ended := func(s *side) {
		if failed == nil && ctx.Err() == nil && (s.child.totals == nil || s.child.broken) {
			failed = s
			cancel()
		}
	}
	for runCh != nil || draftCh != nil {
		select {
		case row, open := <-runCh:
			if !open {
				runCh = nil
				ended(&sides[0])
				continue
			}
			take(row, false)
		case row, open := <-draftCh:
			if !open {
				draftCh = nil
				ended(&sides[1])
				continue
			}
			take(row, true)
		}
	}
	close(stop)
	ticker.Wait()
	for _, s := range sides {
		<-s.child.exited
	}
	feedErr := <-fed

	// How it ended is settled before what is left of the pairs is looked at. The
	// feeder's own word comes before the helpers': it kills them when the
	// recording changed, and they then end without an answer.
	switch {
	case tooFar:
		end(ReplayFailed, "the replay helpers fell too far apart")
		return
	case errors.Is(feedErr, errRecordingChanged):
		end(ReplayFailed, errRecordingChanged.Error())
		return
	case failed != nil:
		end(ReplayFailed, childError(failed.child, failed.which))
		return
	case ctx.Err() != nil:
		end(h.endState(ctx), h.endReason(ctx))
		return
	}
	for _, s := range sides {
		if s.child.totals == nil || s.child.broken {
			end(ReplayFailed, childError(s.child, s.which))
			return
		}
	}
	// What only one side answered: the other ended without it. Not seen with a
	// child that says what it should.
	for _, seq := range slices.Sorted(maps.Keys(pending)) {
		rr.finish(*pending[seq])
	}

	plan.mu.Lock()
	first, last := plan.first, plan.last
	plan.mu.Unlock()
	result := &ReplayResult{
		Source:     ReplaySource{Name: "Recording", Lines: plan.want, From: utc(first), To: utc(last), Capped: plan.capped, Unnumbered: plan.unnumbered},
		RanAt:      timeNow().UTC(),
		RunningRev: in.runningRev, DraftRev: in.draftRev,
		Running: *running.totals,
		Newly:   rr.newly, Nolonger: rr.nolonger, Same: rr.sameAll,
	}
	if draft != nil {
		result.Draft = draft.totals
	}
	rows := rr.rows
	slices.SortFunc(rows, func(a, b Record) int { return cmp.Compare(a.Seq, b.Seq) })
	h.replay.mu.Lock()
	h.replay.result, h.replay.rows = result, rows
	h.replay.mu.Unlock()
	h.setReplay(job, func(j *ReplayJob) {
		j.Done.Running, j.Done.Draft = plan.want, 0
		if draft != nil {
			j.Done.Draft = plan.want
		}
	}, false)
	end(ReplayDone, "")
}

// withWatchdog gives a child the time its own watchdog goes by: the host's
// limit for it, and the grace for the host to act first.
func (h *Host) withWatchdog(header childHeader) childHeader {
	limit := h.replay.replayLimit
	if header.Mode == ModePreview {
		limit = h.replay.previewLimit
	}
	if limit > 0 {
		header.WatchdogMs = (limit + childGrace).Milliseconds()
	}
	return header
}

// endState is how a replay that ctx ended is said to have ended.
func (h *Host) endState(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ReplayFailed
	}
	return ReplayStopped
}

func (h *Host) endReason(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "the replay took too long and was stopped"
	}
	return ""
}

// replayResult is the last result, with whether it is stale now.
func (h *Host) replayResult() (job *ReplayJob, result *ReplayResult) {
	runningRev, draftRev := h.currentRevs()
	r := &h.replay
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.job != nil {
		j := *r.job
		job = &j
	}
	if r.result != nil {
		res := *r.result
		res.Stale = res.RunningRev != runningRev || res.DraftRev != draftRev
		result = &res
	}
	return job, result
}

// replayRows is a page of the rows of the last result, newest first. change is
// "all" or one of the kinds.
func (h *Host) replayRows(change string, offset, limit int) (total int, page []Record) {
	r := &h.replay
	r.mu.Lock()
	defer r.mu.Unlock()
	// Newest first, counted and cut by place: no copy of the rows is made.
	matches := func(rec *Record) bool { return change == "all" || rec.Change == change }
	for i := range r.rows {
		if matches(&r.rows[i]) {
			total++
		}
	}
	offset = min(offset, total)
	for i, seen := len(r.rows)-1, 0; i >= 0 && len(page) < limit; i-- {
		if !matches(&r.rows[i]) {
			continue
		}
		if seen >= offset {
			page = append(page, r.rows[i])
		}
		seen++
	}
	if page == nil {
		page = []Record{}
	}
	return total, page
}

// The preview.

// draftChanged is told whenever the draft is written, replaced or removed, with
// its revision, empty when there is none. What the draft did to the records is
// out of date at once; the preview is run after a pause.
func (h *Host) draftChanged(rev string) {
	p := &h.preview
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	h.endPreviewLocked()
	h.records.SetPreview(nil)
	if rev == "" {
		if p.status != nil {
			p.status = nil
			h.PublishEvent(EventPreview, map[string]any{"preview": nil})
		}
		return
	}
	p.status = &PreviewStatus{DraftRev: rev, RanAt: timeNow().UTC(), State: ReplayRunning}
	h.PublishEvent(EventPreview, map[string]any{"preview": *p.status})
	debounce, gap := p.debounce, p.gap
	if debounce == 0 {
		debounce = previewDebounce
	}
	if gap == 0 {
		gap = previewGap
	}
	wait := max(debounce, time.Until(p.lastStart.Add(gap)))
	gen := p.gen
	h.replay.wg.Add(1)
	p.timer = time.AfterFunc(wait, func() {
		defer h.replay.wg.Done()
		h.runPreview(gen)
	})
}

// endPreviewLocked ends a preview that runs, and one that waits, and makes any
// answer of theirs out of date. The caller holds the preview's lock.
func (h *Host) endPreviewLocked() {
	p := &h.preview
	p.gen++
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	if p.timer != nil && p.timer.Stop() {
		// Its function will not run, so it will not say it is done.
		h.replay.wg.Done()
	}
	p.timer = nil
}

// cancelPreview ends the preview and forgets what it showed: a replay is about
// to use the helpers, or the Host is closing.
func (h *Host) cancelPreview() {
	p := &h.preview
	p.mu.Lock()
	defer p.mu.Unlock()
	h.endPreviewLocked()
	h.records.SetPreview(nil)
	if p.status != nil {
		p.status = nil
		h.PublishEvent(EventPreview, map[string]any{"preview": nil})
	}
}

// previewResult says how the preview ended, if it is still the one asked for.
func (h *Host) previewResult(gen int, state, reason string, sides map[int64]DraftSide) {
	p := &h.preview
	p.mu.Lock()
	if p.gen != gen || p.status == nil {
		p.mu.Unlock()
		return
	}
	p.cancel = nil
	p.status.State = state
	p.status.Reason = nil
	if reason != "" {
		p.status.Reason = &reason
	}
	status := *p.status
	if state == ReplayDone {
		h.records.SetPreview(sides)
	}
	p.mu.Unlock()
	h.PublishEvent(EventPreview, map[string]any{"preview": status})
}

// runPreview runs the draft over the raw-line ring, if it is still the draft
// the preview was asked for.
func (h *Host) runPreview(gen int) {
	p := &h.preview
	data, rev, cfgGen := h.runningConfig()
	f := &h.files
	f.mu.Lock()
	in := h.inputsLocked(data, rev, cfgGen)
	f.mu.Unlock()
	p.mu.Lock()
	if p.gen != gen || p.status == nil || in.draft == nil || in.draftRev != p.status.DraftRev {
		// A newer write has its own timer, or the draft is gone.
		p.mu.Unlock()
		return
	}
	if h.jobs.occupied() {
		// A replay has the helpers; try again after it.
		gap := p.gap
		if gap == 0 {
			gap = previewGap
		}
		h.replay.wg.Add(1)
		p.timer = time.AfterFunc(gap, func() {
			defer h.replay.wg.Done()
			h.runPreview(gen)
		})
		p.mu.Unlock()
		return
	}
	limit := h.replay.previewLimit
	if limit == 0 {
		limit = previewLimit
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	p.cancel = cancel
	p.lastStart = time.Now()
	p.mu.Unlock()
	defer cancel()

	ring := h.rawLines.Ring()
	// What is received from here on is not in the preview.
	p.mu.Lock()
	if p.gen == gen && p.status != nil {
		p.status.RanAt = timeNow().UTC()
	}
	p.mu.Unlock()
	if len(ring) == 0 {
		h.previewResult(gen, ReplayDone, "", map[int64]DraftSide{})
		return
	}
	header := h.withWatchdog(childHeader{Config: in.draft, Dir: in.dir, Mode: ModePreview, StepIDs: in.draftIDs, Lines: len(ring)})
	p.children.Add(1)
	c, err := h.startChild(ctx, header)
	if err != nil {
		h.previewResult(gen, ReplayFailed, "the replay helper could not start", nil)
		return
	}
	go func() {
		_ = feedChildren(func(w io.Writer) error {
			out := bufio.NewWriterSize(w, 64<<10)
			for _, line := range ring {
				data, err := json.Marshal(line)
				if err != nil {
					return err
				}
				if _, err := out.Write(append(data, '\n')); err != nil {
					return err
				}
			}
			return out.Flush()
		}, c)
	}()
	sides := map[int64]DraftSide{}
	for row := range c.rows {
		if row.rec != nil {
			sides[row.seq] = DraftSide{Outcome: row.rec.Outcome, Trace: row.rec.Trace}
		} else {
			sides[row.seq] = DraftSide{Outcome: droppedOutcome(), Trace: []core.TraceRow{}}
		}
	}
	<-c.exited
	switch {
	case ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		h.previewResult(gen, ReplayFailed, "the preview took too long and was stopped", nil)
	case ctx.Err() != nil:
		// Cancelled by a newer write or a replay, which say for themselves.
	case c.totals == nil || c.broken:
		h.previewResult(gen, ReplayFailed, childError(c, "draft"), nil)
	default:
		h.previewResult(gen, ReplayDone, "", sides)
	}
}
