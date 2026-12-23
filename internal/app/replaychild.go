package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
	"gomodules.xyz/envsubst"
)

// The replay child: a copy of this program that runs a config over recorded
// lines and says what it did. A replay and the preview of a draft run in one,
// because a config is written by the session and the lines are real radio
// traffic: neither may reach the program's own globals, files or network.
//
// It reads standard input: a header line, then the lines of the bundle. It
// writes standard output: progress, one row for each message, and the totals.
// What it reads and writes is the only way in or out. In the child:
//   - the config is read with Options{Sandbox: true}: no secret file is read;
//   - no log is written (the output is discarded: a log line may hold message text);
//   - no module is started, no annotator is run (only what the bundle holds is
//     used, when the options match), no receiver is called, no model is asked;
//   - the database is in memory, and every connection made through the program's
//     dialer, which is every one a receiver, an annotator or a model makes, and
//     every HTTP request through the default transport, is refused. A connection
//     made another way is not: what keeps it out is that none of those is ever
//     called.
//
// The host starts it from this program's own path, with a scrubbed
// environment, and kills it on a stop, on a timeout and when the host ends. It
// ends itself when its input ends before the bundle does, which is what a
// parent that died looks like, and when it cannot write.

// The modes of a child, which differ in how long it may take.
const (
	ModeReplay  = "replay"
	ModePreview = "preview"
)

// The most a child may run before it ends itself, by mode: the host's own
// limits, which kill it first, plus a little.
const (
	replayLimit  = 15 * time.Minute
	previewLimit = 60 * time.Second
	childGrace   = 10 * time.Second
)

// ChildArg is what starts the program as a replay child. It is the only
// argument, and it is not in the usage.
const ChildArg = "-replay-child"

// The longest line a child reads or the host reads from one. A recorded line
// is at most MaxLineBytes, and the rest is its numbers and annotations.
const maxChildLine = 4 << 20

// unsettledHook is told how many lines the helper holds unsettled, each time that
// changes, so that a test can see the list stay short. Nothing sets it in the
// program.
var unsettledHook func(n int)

var stepIDForm = regexp.MustCompile(`^[sn][0-9]{1,4}$`)

// childHeader is the first line of a child's input.
type childHeader struct {
	// Config is the text of the config to run, and Dir the folder its relative
	// paths are read from.
	Config []byte `json:"config"`
	Dir    string `json:"dir"`
	Mode   string `json:"mode"`
	// StepIDs name the config's steps, in order, in the child's rows and totals.
	StepIDs []string `json:"stepIds"`
	// Lines is how many lines of the bundle follow. Fewer is an input that was
	// cut off.
	Lines int `json:"lines"`
	// WatchdogMs is how long the child may run before it ends itself, when it is
	// less than its mode's own limit.
	WatchdogMs int64 `json:"watchdogMs,omitempty"`
}

// checkHeader says what is wrong with a header, or nil.
func (h childHeader) check() error {
	if h.Mode != ModeReplay && h.Mode != ModePreview {
		return errors.New("unknown mode")
	}
	if h.Lines < 0 || h.WatchdogMs < 0 {
		return errors.New("negative count")
	}
	for _, id := range h.StepIDs {
		if !stepIDForm.MatchString(id) {
			return errors.New("bad step id")
		}
	}
	return nil
}

// childOut is one line of a child's output: exactly one field is set. Failed
// is one of a few fixed words and never a message or a line of the config.
type childOut struct {
	Progress *int    `json:"progress,omitempty"`
	Row      *Record `json:"row,omitempty"`
	// Seen is the number of a line that made no row: dropped at intake, not a
	// message, or merged into a longer copy of its block.
	Seen   *int64  `json:"seen,omitempty"`
	Totals *Totals `json:"totals,omitempty"`
	Failed string  `json:"failed,omitempty"`
}

// The words of childOut.Failed.
const (
	failHeader = "header"
	failConfig = "config"
	failInput  = "input"
	failStart  = "start"
)

// Totals are what a config did to the lines of a replay. The names are part of
// the HTTP API. A message is counted once: it is skipped (not a message),
// dropped at intake, filtered, finished (passed every step with nothing to
// send) or would send, so Read is the sum of those.
type Totals struct {
	Read        int           `json:"read"`
	Skipped     int           `json:"skipped"`
	Intake      []IntakeCount `json:"intake"`
	IntakeTotal int           `json:"intakeTotal"`
	// Filtered is by the id of the step that filtered the message.
	Filtered map[string]int `json:"filtered"`
	// NotChecked is by the id of a step with a check that could not be made, for
	// each message it was not made for.
	NotChecked map[string]int `json:"notChecked"`
	// AnnotatorSkipped are the steps with an annotator that did not run: the
	// recording holds nothing of it that its options still match.
	AnnotatorSkipped []string `json:"annotatorSkipped"`
	FilteredTotal    int      `json:"filteredTotal"`
	Finished         int      `json:"finished"`
	// WouldSend is by receiver, for each message that would be sent to it.
	WouldSend      map[string]int `json:"wouldSend"`
	WouldSendTotal int            `json:"wouldSendTotal"`
	Seconds        float64        `json:"seconds"`
}

// tally collects Totals from the traces of a child's messages.
type tally struct {
	mu      sync.Mutex
	started time.Time
	t       Totals
	skipped map[string]bool
}

func newTally() *tally {
	return &tally{started: time.Now(), skipped: map[string]bool{}, t: Totals{
		Intake: []IntakeCount{}, Filtered: map[string]int{}, NotChecked: map[string]int{},
		AnnotatorSkipped: []string{}, WouldSend: map[string]int{},
	}}
}

// add counts a finished message.
func (a *tally) add(snap *core.Trace) {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := snap.Outcome()
	switch out.State {
	case core.StateFiltered:
		a.t.Filtered[out.StepID]++
		a.t.FilteredTotal++
	case core.StateWouldSend:
		a.t.WouldSendTotal++
	default:
		a.t.Finished++
	}
	for _, id := range out.Unchecked {
		a.t.NotChecked[id]++
	}
	for _, row := range snap.Rows {
		switch {
		case row.Kind == core.KindAnnotate && row.Result == core.ResultSkipped:
			a.skipped[row.StepID] = true
		case row.Kind == core.KindSend && row.Result == core.ResultWouldSend:
			a.t.WouldSend[row.Receiver]++
		}
	}
}

// totals are the totals so far, with what the counters hold of the lines that
// were not messages or never reached a step.
func (a *tally) totals(read int) Totals {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.t
	t.Read = read
	t.Skipped = int(BadLines.Load()) // #nosec G115 -- a count of lines, far below the int range
	dropped := DroppedMessages.Snapshot()
	for _, reason := range slices.Sorted(maps.Keys(dropped)) {
		t.Intake = append(t.Intake, IntakeCount{reason, dropped[reason]})
		t.IntakeTotal += int(dropped[reason]) // #nosec G115 -- a count of messages, far below the int range
	}
	t.AnnotatorSkipped = slices.Sorted(maps.Keys(a.skipped))
	if t.AnnotatorSkipped == nil {
		t.AnnotatorSkipped = []string{}
	}
	t.Seconds = time.Since(a.started).Seconds()
	return t
}

// refusingTransport is the network of a child: there is none.
type refusingTransport struct{}

func (refusingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("a replay does not use the network")
}

// readLine reads one line of at most limit bytes, without its end. A line that
// is longer is an error, and so is a stream that ends in the middle of one.
func readLine(r *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > limit+1 {
			return nil, errors.New("line too long")
		}
		line = append(line, part...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) && len(line) > 0 {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
		return bytes.TrimRight(line, "\r\n"), nil
	}
}

// childOutput writes a child's output, one JSON object to a line. The first
// write that fails is kept, and the child ends: nobody is reading.
type childOutput struct {
	mu  sync.Mutex
	w   *bufio.Writer
	err error
}

func (o *childOutput) write(v childOut) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.err != nil {
		return
	}
	data, err := json.Marshal(v)
	if err == nil {
		_, err = o.w.Write(append(data, '\n'))
	}
	o.err = err
}

func (o *childOutput) flush() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.err == nil {
		o.err = o.w.Flush()
	}
	return o.err
}

// RunReplayChild is the child: it reads a header and a bundle from in, writes
// rows and totals to out, and returns the exit code. It changes the globals of
// the process, which is its own: it is not for a process that does anything else.
func RunReplayChild(in io.Reader, out io.Writer) int {
	// First of all: a log line may hold the text of a message.
	log.SetOutput(io.Discard)
	http.DefaultTransport = refusingTransport{}
	output := &childOutput{w: bufio.NewWriterSize(out, 64<<10)}
	fail := func(why string) int {
		output.write(childOut{Failed: why})
		_ = output.flush()
		return 1
	}
	input := bufio.NewReaderSize(in, 64<<10)
	line, err := readLine(input, maxChildLine)
	if err != nil {
		return fail(failHeader)
	}
	var header childHeader
	if json.Unmarshal(line, &header) != nil || header.check() != nil {
		return fail(failHeader)
	}
	// The host kills the child at its limit; this is for when it cannot.
	limit := replayLimit
	if header.Mode == ModePreview {
		limit = previewLimit
	}
	limit += childGrace
	if header.WatchdogMs > 0 {
		limit = min(limit, time.Duration(header.WatchdogMs)*time.Millisecond)
	}
	watchdog := time.AfterFunc(limit, func() { os.Exit(4) })
	defer watchdog.Stop()

	loaded, _, err := config.Parse(header.Config, header.Dir, config.Options{Sandbox: true})
	if err != nil || len(header.StepIDs) != len(loaded.Config.Steps) {
		return fail(failConfig)
	}
	// Nothing may be written or kept: not a database, not a recording.
	adjustLoaded(&loaded, true)
	config.Commit(loaded)
	// After the config: loading it sets the rules a config asks for.
	core.DenyDials()
	core.Settings.Database.Enabled = false
	if err := core.InitDatabase(); err != nil {
		return fail(failStart)
	}
	if err := Migrate(); err != nil {
		return fail(failStart)
	}

	q := NewMessageQueue(1)
	defer q.State.Close()
	p := newPipeline(config.Active.Steps, q.State, header.StepIDs)
	p.NoSend, p.noAnnotate = true, true
	p.hashSteps()
	// A model is never asked: its filter says its check was not made.
	llm := core.LLMStateOf(q.State)
	llm.Off = true
	llm.Report = func(string) {}
	annotations := map[int64]Annotations{}
	p.recorded = func(seq int64) Annotations { return annotations[seq] }

	count := newTally()
	var (
		work     sync.Mutex // one message at a time, whichever goroutine delivers it
		emitted  = map[int64]bool{}
		recorded = core.FilterNow()
		done     int
	)
	defer func(old func() time.Time) { core.FilterNow = old }(core.FilterNow)
	core.FilterNow = func() time.Time { return recorded }
	p.OnTrace = func(t *core.Trace) {
		snap := t.Snapshot()
		if snap.Seq == 0 || emitted[snap.Seq] {
			return
		}
		emitted[snap.Seq] = true
		delete(annotations, snap.Seq)
		count.add(snap)
		snap.ID = fmt.Sprintf("r%d", snap.Seq)
		rec := recordOf(snap, 0)
		output.write(childOut{Row: &rec})
	}
	process := func(item core.APMessageQeueueItem) {
		work.Lock()
		defer work.Unlock()
		// A message without a time keeps that of the one before.
		if at := item.Message.Summary().At; !at.IsZero() {
			recorded = at
		}
		item.Since = time.Time{}
		recoverProcessing(item, p.Process)
		MarkProcessed(item)
		if done++; done%historyEvery == 0 {
			pruneHistory()
		}
	}

	// A block that waits for its longest copy waits by the recorded time of the
	// lines, never by the clock, so that what merges is the same on every run.
	holdFor := time.Duration(core.Settings.ACARSHub.Intake.WaitForLongestSeconds) * time.Second
	var holdNow time.Time
	q.Hold.SetClock(func() time.Time { return holdNow })
	// A line that made no row (it was dropped, was not a message, or was merged
	// into a longer copy of its block) is told to the host once nothing can still
	// deliver it, so that the host keeps no record of it meanwhile. A line that
	// did not go to the hold is told at once: it was delivered or lost within its
	// own ingest. A line that did is released by the time of its block's first copy
	// plus the wait, which is no later than the time of the line plus the wait,
	// and the hold is released up to the recorded time before each line: so it is
	// told once the recorded time has gone that far past its own. The list is
	// then the lines of one wait of recorded time, however long a block is held.
	type heldLine struct {
		seq    int64
		settle time.Time
	}
	var held []heldLine
	tell := func(seq int64) {
		if !emitted[seq] {
			emitted[seq] = true
			output.write(childOut{Seen: &seq})
		}
		delete(annotations, seq)
	}
	settleNow := func(seq int64) {
		work.Lock()
		defer work.Unlock()
		tell(seq)
	}
	settle := func(all bool) {
		n := 0
		for n < len(held) && (all || !holdNow.Before(held[n].settle)) {
			n++
		}
		if n == 0 {
			return
		}
		work.Lock()
		defer work.Unlock()
		for _, line := range held[:n] {
			tell(line.seq)
		}
		held = held[n:]
	}
	watchUnsettled := func() {
		if unsettledHook != nil {
			unsettledHook(len(held))
		}
	}

	// one handles one line, and counts it skipped when it panics on it.
	one := func(raw RawLine, text []byte) (held bool) {
		defer func() {
			if recover() != nil {
				BadLines.Add(1)
			}
		}()
		if holdFor > 0 {
			if m, err := DecodeLine(text); err == nil {
				if at := m.Summary().At; at.After(holdNow) {
					holdNow = at
				}
			}
			q.Hold.ReleaseDue(holdNow)
		}
		// The source and the tag it had live: copies of a block are held by source,
		// and a step may filter on the tag.
		return ingestAt(raw.Seq, raw.Source, raw.Tag, text, q, process)
	}

	read := 0
	var lastSeq int64
	lastProgress := time.Now()
	for range header.Lines {
		line, err := readLine(input, maxChildLine)
		if err != nil {
			// The parent is gone, or sent what it should not have.
			return fail(failInput)
		}
		var raw RawLine
		// The numbers rise: a line is one row, and the host pairs the two sides by it.
		if json.Unmarshal(line, &raw) != nil || raw.Seq <= lastSeq {
			return fail(failInput)
		}
		lastSeq = raw.Seq
		read++
		if len(raw.Line) > MaxLineBytes {
			skipLine(raw.Source, "longer than 1 MiB")
			settleNow(raw.Seq)
		} else if text := bytes.TrimSpace(raw.Line); len(text) == 0 {
			read--
			continue
		} else {
			if len(raw.Ann) > 0 {
				work.Lock()
				annotations[raw.Seq] = raw.Ann
				work.Unlock()
			}
			if one(raw, text) {
				held = append(held, heldLine{raw.Seq, holdNow.Add(holdFor)})
			} else {
				settleNow(raw.Seq)
			}
		}
		watchUnsettled()
		settle(false)
		watchUnsettled()
		if time.Since(lastProgress) > 200*time.Millisecond {
			lastProgress = time.Now()
			output.write(childOut{Progress: &read})
			if output.flush() != nil {
				return 3
			}
		}
	}
	func() {
		defer func() {
			if recover() != nil {
				BadLines.Add(1)
			}
		}()
		q.Hold.Flush()
	}()
	settle(true)
	work.Lock()
	totals := count.totals(read)
	work.Unlock()
	output.write(childOut{Progress: &read})
	output.write(childOut{Totals: &totals})
	if output.flush() != nil {
		return 3
	}
	return 0
}

// historyEvery is how many messages pass between two prunings of the history.
const historyEvery = 256

// pruneHistory deletes the processed messages the filters can no longer look
// back at. Only the similarity filter reads the history, and no further than
// similarityHistory rows of each kind, so a replay holds that many and not every
// message of the recording.
func pruneHistory() {
	keep := similarityHistory()
	for _, model := range Models {
		query := core.DB.Unscoped().Where("processed = ?", true)
		if keep > 0 {
			var before []uint
			if core.DB.Model(model).Where("processed = ?", true).Order("id DESC").Offset(keep-1).Limit(1).Pluck("id", &before).Error != nil || len(before) == 0 {
				continue
			}
			query = query.Where("id < ?", before[0])
		}
		_ = query.Delete(model).Error
	}
}

// childEnvironment is what a child's environment holds: where to find programs,
// the time zone, the memory limit and the variables the config names. Nothing
// else of this process's is passed on.
func childEnvironment(config []byte) []string {
	env := []string{"GOMEMLIMIT=512MiB"}
	for _, name := range []string{"PATH", "SYSTEMROOT", "TZ"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	for _, name := range referencedVariables(config) {
		if value, ok := os.LookupEnv(name); ok && !childVariableDenied(name) && !slices.ContainsFunc(env, func(e string) bool { return strings.EqualFold(strings.SplitN(e, "=", 2)[0], name) }) {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// childVariableDenied tells whether a variable could change how the child runs
// instead of what its config says: the Go runtime's, and the ones a program
// loader reads. A config may name them, and the child then reads them empty.
func childVariableDenied(name string) bool {
	upper := strings.ToUpper(name)
	switch {
	case strings.HasPrefix(upper, "LD_"), strings.HasPrefix(upper, "DYLD_"), strings.HasPrefix(upper, "GODEBUG"):
		return true
	}
	return slices.Contains([]string{"GOGC", "GOMEMLIMIT", "GOMAXPROCS", "GOTRACEBACK", "GOFLAGS", "GOMAXSTACK", "GORACE", "GOCOVERDIR", "GOTOOLCHAIN", "GOROOT", "GOPATH", "GOEXPERIMENT", "GOARCH", "GOOS"}, upper)
}

// referencedVariables are the names the config reads from the environment, in
// every form the loader substitutes: it is asked what each is, so that this
// cannot differ from it.
func referencedVariables(config []byte) []string {
	var names []string
	_, _ = envsubst.Eval(string(config), func(name string) string {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
		return ""
	})
	return names
}

// ReplayChildMain runs the child on standard input and output, for main. It
// refuses to read from a terminal: the child is not for a person to run.
func ReplayChildMain() int {
	if info, err := os.Stdin.Stat(); err != nil || info.Mode()&os.ModeCharDevice != 0 {
		_, _ = fmt.Fprintln(os.Stderr, ChildArg+" is the program's own helper: it is started by the web interface, not by hand")
		return 2
	}
	return RunReplayChild(os.Stdin, os.Stdout)
}
