package app

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// Replay runs the messages saved in the file at path ("-" for standard input)
// through the loaded config, one at a time, with nothing sent or looked up, and
// writes totals to out. It returns the exit code.
func Replay(path string, out io.Writer) int {
	var input io.Reader = os.Stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		defer func() { _ = f.Close() }()
		input = f
	}
	// Never the configured database. A disabled one is in memory.
	core.Settings.Database.Enabled = false
	err := core.InitDatabase()
	if err == nil {
		err = Migrate()
	}
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "error: unable to open the database:", err)
		return 1
	}
	q := NewMessageQueue(1)
	defer q.State.Close()
	p := NewPipeline(config.Active.Steps, q.State)
	p.NoSend, p.noAnnotate = true, true
	// A model is only asked in a dry run too: it is sent the message text.
	llm := core.LLMStateOf(q.State)
	llm.Off = !core.DryRun
	p.askModels = core.DryRun
	llm.Report = func(line string) { _, _ = fmt.Fprintln(out, line) }

	recorded := core.FilterNow()
	defer func(old func() time.Time) { core.FilterNow = old }(core.FilterNow)
	core.FilterNow = func() time.Time { return recorded }
	process := func(item core.APMessageQeueueItem) {
		// A message without a time keeps that of the one before.
		if at := item.Message.Summary().At; !at.IsZero() {
			recorded = at
		}
		// The file is read no faster than this processes it.
		item.Since = time.Time{}
		recoverProcessing(item, p.Process)
		MarkProcessed(item)
	}
	hold := holdByLines(q)
	err = ReadLines("replay", input, func(line []byte) {
		hold.pass(RawLine{Line: line})
		Ingest("replay", "", line, q, process)
	})
	// No line follows that could end a wait.
	q.Hold.Flush()
	writeTotals(out)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "error: unable to read all of the input:", err)
		return 1
	}
	return 0
}

// lineHold has the blocks of a replay wait for their longest copy by the time that
// passed between the lines, never by the clock of this computer: what merges is then
// the same on every run, and no timer delivers a block beside the reader.
type lineHold struct {
	hold *LongestHold
	// How long a block is held, 0 when none is.
	wait time.Duration
	// The hold's clock. It starts at nothing: only how far it moves matters.
	now time.Time
	// The newest time a line had.
	last time.Time
}

// maxLineStep is the longest time that is believed to have passed between two lines.
const maxLineStep = time.Hour

// holdByLines makes the hold of q wait by the lines it is told of with pass.
func holdByLines(q *MessageQueue) *lineHold {
	h := &lineHold{hold: &q.Hold, wait: time.Duration(core.Settings.ACARSHub.Intake.WaitForLongestSeconds) * time.Second}
	q.Hold.SetClock(func() time.Time { return h.now })
	return h
}

// pass moves the clock to the next line, which is then taken in, and lets go the
// blocks whose wait has ended: by when the line was received, if that is known, else
// by the time it says. A step of more than an hour, either way, is taken for a decoder
// with a wrong clock, or one that was set: how long it took is not known, so the clock
// stays and goes on from there.
// shortcut: after a real gap of more than an hour a block waits one line longer, and
// if that line is a copy of it the two are merged; and a line dated up to an hour
// ahead stops the clock until the others get there. Keep a clock for each source if
// either is ever seen to matter.
func (h *lineHold) pass(raw RawLine) {
	if h.wait <= 0 {
		return
	}
	at := raw.At
	if at.IsZero() {
		at = timeOf(raw.Line)
	}
	if at.IsZero() {
		return
	}
	switch step := at.Sub(h.last); {
	case step > maxLineStep, step < -maxLineStep:
		h.last = at
	case step > 0:
		h.last, h.now = at, h.now.Add(step)
		h.hold.ReleaseDue(h.now)
	}
}

// writeTotals writes what happened to the replayed messages. No message text.
func writeTotals(out io.Writer) {
	line := func(format string, args ...any) { _, _ = fmt.Fprintf(out, format+"\n", args...) }
	asked := core.DryRun && usesLLM()
	if asked {
		line("Replay: nothing was sent to a receiver. The LLM was asked; nothing else was looked up.")
	} else {
		line("Replay: nothing was sent or looked up.")
		if usesLLM() {
			line("LLM filters and annotators were skipped: add -dry-run to ask the model.")
		}
	}
	var annotators []string
	for i := range config.Active.Steps {
		for _, a := range config.Active.Steps[i].Annotate.Modules() {
			ran := asked && a == core.Annotator(&config.Active.Steps[i].Annotate.LLM)
			if a.Configured() && !ran {
				annotators = append(annotators, fmt.Sprintf("step %d %s", i+1, a.Name()))
			}
		}
	}
	if len(annotators) > 0 {
		line("Annotators were skipped (%s), so filters that need their fields could not check them.", strings.Join(annotators, ", "))
	}
	// Every line ends up in exactly one of these.
	read := BadLines.Load() + DroppedMessages.Total() + FilteredBy.Total() + Finished.Load() + Panics.Load()
	line("lines read: %d", read)
	line("skipped: %d", BadLines.Load())
	line("dropped at intake: %d", DroppedMessages.Total())
	dropped := DroppedMessages.Snapshot()
	for _, reason := range slices.Sorted(maps.Keys(dropped)) {
		line("  %s: %d", reason, dropped[reason])
	}
	line("filtered: %d", FilteredBy.Total())
	filtered := FilteredBy.Snapshot()
	for i := range config.Active.Steps {
		for _, f := range config.Active.Steps[i].Filter.Modules() {
			if f.Configured() {
				line("  step %d %s: %d", i+1, f.Name(), filtered[StepModule{i + 1, f.Name()}])
			}
		}
	}
	if n := Panics.Load(); n > 0 {
		line("crashed while processing: %d", n)
	}
	line("finished all steps: %d", Finished.Load())
	if asked {
		line("LLM: %d requests, %d from the cache, %d failed, %d skipped", core.LLMRequests.Load(), core.LLMCacheHits.Load(), core.LLMFailures.Load(), core.LLMSkipped.Load())
	}
	line("would send:")
	would := WouldSend.Snapshot()
	for _, receiver := range slices.Sorted(maps.Keys(would)) {
		line("  %s: %d", receiver, would[receiver])
	}
}

// usesLLM tells whether a step asks a model.
func usesLLM() bool {
	for i := range config.Active.Steps {
		if config.Active.Steps[i].Filter.LLM.Configured() || config.Active.Steps[i].Annotate.LLM.Configured() {
			return true
		}
	}
	return false
}

// The most lines a replay of the recording runs: the newest of those asked for.
// A variable so that a test need not write a hundred thousand lines.
var replayMaxLines = 100_000

// recRange says which lines of the recording a replay runs.
type recRange struct {
	// last is the newest this many lines, when set.
	last int
	// from and to are the times of the messages, when either is set.
	from, to time.Time
}

// ranged tells whether the range is by time.
func (r recRange) ranged() bool { return !r.from.IsZero() || !r.to.IsZero() }

// recSegment is a pair of the recording's files: the lines are numbered from
// start, one after the other, which is how the recorder writes a segment: it
// closes one at a gap. span is how many numbers lie between start and the next
// segment's start, -1 for the newest.
type recSegment struct {
	start, span int64
	raw, ann    string
}

// recordingSegments lists the pairs in dir, oldest first. A folder that is not
// there, or is a link, is no recording.
func recordingSegments(dir string) []recSegment {
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var segs []recSegment
	for _, e := range entries {
		m := rawNameRE.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		start, _ := strconv.ParseInt(m[1], 10, 64)
		segs = append(segs, recSegment{start: start, raw: filepath.Join(dir, e.Name()), ann: filepath.Join(dir, annName(start))})
	}
	slices.SortFunc(segs, func(a, b recSegment) int { return cmp.Compare(a.start, b.start) })
	for i := range segs {
		segs[i].span = -1
		if i+1 < len(segs) {
			segs[i].span = segs[i+1].start - segs[i].start
		}
	}
	return segs
}

// hasRecording tells whether dir holds a line.
func hasRecording(dir string) bool {
	for _, s := range recordingSegments(dir) {
		if info, err := os.Stat(s.raw); err == nil && info.Size() > 0 {
			return true
		}
	}
	return false
}

// origin is where a line came from: the name of its source and its tag. A
// recorded line has the origin of the latest marker at or before it in its
// segment's sidecar.
type origin struct{ source, tag string }

// sidecar is what a segment's sidecar holds: what the annotators added to lines,
// and the markers of where lines came from.
type sidecar struct {
	ann     map[int64]Annotations
	markers map[int64]origin
}

// readSidecar reads the sidecar of a segment. A sidecar that cannot be read, or
// a line of it, is left out: the raw lines are what a replay needs. An entry may
// hold both a marker (src) and annotations (by).
func readSidecar(path string) sidecar {
	side := sidecar{ann: map[int64]Annotations{}, markers: map[int64]origin{}}
	f, err := os.Open(path) //nolint:gosec // a file of the recording folder
	if err != nil {
		return side
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := readLine(r, maxChildLine)
		if err != nil {
			return side
		}
		var entry struct {
			Seq    int64       `json:"seq"`
			By     Annotations `json:"by"`
			Source *string     `json:"src"`
			Tag    string      `json:"tag"`
		}
		if json.Unmarshal(line, &entry) != nil || entry.Seq <= 0 {
			continue
		}
		if len(entry.By) > 0 {
			side.ann[entry.Seq] = entry.By
		}
		if entry.Source != nil {
			side.markers[entry.Seq] = origin{*entry.Source, entry.Tag}
		}
	}
}

// scanRecording calls fn with each line of segs, oldest first, numbered from its
// segment's start, until fn says to stop or ctx ends. A last line that has no
// end yet, which the recorder is writing, is left out. A line longer than
// MaxLineBytes is passed cut to one byte more, which is long enough to be
// skipped. Nothing of a line is kept or logged here.
//
// The numbers are not in the files: a line is numbered by its place in its
// segment, which is right for every segment this program writes, because the
// recorder closes a segment whenever the next number is not the one after the
// last line's (a pause for the disk, a failed write, a line that is not
// recorded). A file that is not so, made by hand or damaged, is not numbered:
// one with more lines than the numbers before the next segment starts, or whose
// sidecar names a line past its last, is left out whole, and left says how many
// lines that is.
func scanRecording(ctx context.Context, segs []recSegment, annotations bool, fn func(RawLine) bool) (left int, err error) {
	for _, s := range segs {
		f, err := os.Open(s.raw) //nolint:gosec // a file of the recording folder
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// Deleted by the recorder, which keeps to its cap.
				continue
			}
			return left, errors.New("the recording cannot be read")
		}
		// The sidecar is read before the lines are counted, so that a line it
		// names is a line that is counted.
		side := readSidecar(s.ann)
		n, err := countRecorded(f)
		if err == nil {
			_, err = f.Seek(0, io.SeekStart)
		}
		if err != nil {
			_ = f.Close()
			return left, errors.New("the recording cannot be read")
		}
		if !numberable(s, n, side.ann) {
			_ = f.Close()
			left += int(n) // #nosec G115 -- a count of lines in one file
			continue
		}
		if !annotations {
			side.ann = nil
		}
		more, err := scanSegment(ctx, f, s.start, side, fn)
		_ = f.Close()
		if err != nil || !more {
			return left, err
		}
	}
	return left, nil
}

// numberable tells whether a segment of n lines can have its lines numbered from
// its start. A segment the recorder wrote can: it holds the numbers start to
// start+n-1 and no others. This is the defence for a file that is not so: it
// cannot if it has more lines than numbers before the next segment starts, or if
// the sidecar holds the annotations of a line the segment's lines do not reach,
// which is how a gap shows in the newest segment, that has no next one to show
// it. A marker is not looked at: the recorder writes one before the line it is
// for, and a line that then failed to be written leaves one without a line.
func numberable(s recSegment, n int64, ann map[int64]Annotations) bool {
	if s.span >= 0 && n > s.span {
		return false
	}
	for seq := range ann {
		if seq >= s.start+n && (s.span < 0 || seq < s.start+s.span) {
			return false
		}
	}
	return true
}

// countRecorded counts the lines of f that have an end.
func countRecorded(f *os.File) (n int64, err error) {
	buf := make([]byte, 64<<10)
	for {
		read, err := f.Read(buf)
		n += int64(bytes.Count(buf[:read], []byte{'\n'}))
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}

// readRecorded reads the next line of a segment, without its end, kept to
// MaxLineBytes+1 bytes. It reports false where there is no further line with an
// end.
func readRecorded(r *bufio.Reader) ([]byte, bool) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line) <= MaxLineBytes {
			line = append(line, part...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return nil, false
		}
		break
	}
	line = bytes.TrimRight(line, "\r\n")
	if len(line) > MaxLineBytes {
		return line[:MaxLineBytes+1], true
	}
	return line, true
}

// scanSegment passes the lines of a segment to fn, each with the origin of the
// latest marker at or before it: a segment with no marker gives an empty source
// and tag.
func scanSegment(ctx context.Context, f *os.File, start int64, side sidecar, fn func(RawLine) bool) (more bool, err error) {
	r := bufio.NewReaderSize(f, 256<<10)
	var from origin
	for seq := start; ; seq++ {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		line, ok := readRecorded(r)
		if !ok {
			return true, nil
		}
		if m, marked := side.markers[seq]; marked {
			from = m
		}
		// A blank line is numbered and left out.
		if len(line) > MaxLineBytes {
			if !fn(RawLine{Seq: seq, Line: line, Source: from.source, Tag: from.tag}) {
				return false, nil
			}
		} else if text := bytes.TrimSpace(line); len(text) > 0 {
			if !fn(RawLine{Seq: seq, Line: text, Ann: side.ann[seq], Source: from.source, Tag: from.tag}) {
				return false, nil
			}
		}
	}
}

// recPlan is which lines of the recording a replay runs.
type recPlan struct {
	segs []recSegment
	rng  recRange
	// skip of the lines that match are not run, to leave the newest want.
	skip, want int
	// More lines matched than are run.
	capped bool
	// Lines of segments that could not be numbered, which are left out.
	unnumbered int
	// The times of the first and the last line that is run, set by the first
	// that reads them.
	mu          sync.Mutex
	first, last time.Time
}

// selects tells whether a line is in the range.
func (p *recPlan) selects(line []byte) bool {
	if !p.rng.ranged() {
		return true
	}
	message, err := DecodeLine(line)
	if err != nil {
		return false
	}
	at := message.Summary().At
	return !at.IsZero() && (p.rng.from.IsZero() || !at.Before(p.rng.from)) && (p.rng.to.IsZero() || !at.After(p.rng.to))
}

// planRecording reads the recording once to count the lines of the range, and
// works out which of them are run.
// shortcut: the range is read twice (here, to count, and when the lines are
// sent), and a range by time decodes each line both times; keep an index of the
// segments' times if recordings of gigabytes are replayed by time often.
func planRecording(ctx context.Context, dir string, rng recRange) (*recPlan, error) {
	p := &recPlan{segs: recordingSegments(dir), rng: rng}
	matches := 0
	left, err := scanRecording(ctx, p.segs, false, func(raw RawLine) bool {
		if p.selects(raw.Line) {
			matches++
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	p.unnumbered = left
	p.want = min(matches, replayMaxLines)
	if rng.last > 0 {
		p.want = min(matches, rng.last, replayMaxLines)
	} else {
		p.capped = matches > p.want
	}
	p.skip = matches - p.want
	return p, nil
}

// errRecordingChanged is a recording that lost lines between the two readings.
var errRecordingChanged = errors.New("the recording changed while it was read")

// feed writes the lines of the plan to w as the lines of a bundle, one JSON
// object to a line, and notes the times of the first and the last. The
// recording is read once, whatever w feeds.
func (p *recPlan) feed(ctx context.Context, w io.Writer) error {
	out := bufio.NewWriterSize(w, 64<<10)
	matched, written := 0, 0
	var writeErr error
	_, err := scanRecording(ctx, p.segs, true, func(raw RawLine) bool {
		if !p.selects(raw.Line) {
			return true
		}
		matched++
		if matched <= p.skip {
			return true
		}
		if written == 0 || written == p.want-1 {
			p.note(raw.Line, written == 0)
		}
		data, err := json.Marshal(raw)
		if err == nil {
			_, err = out.Write(append(data, '\n'))
		}
		if err != nil {
			writeErr = err
			return false
		}
		written++
		return written < p.want
	})
	switch {
	case err != nil:
		return err
	case writeErr != nil:
		// A helper that ended is why the recording could not be sent.
		return writeErr
	case ctx.Err() != nil:
		// Ended from outside: the lines it did not reach were not lost.
		return ctx.Err()
	case written < p.want:
		return errRecordingChanged
	}
	return out.Flush()
}

// note keeps the time of the message in line, as the first or the last.
func (p *recPlan) note(line []byte, first bool) {
	message, err := DecodeLine(line)
	if err != nil {
		return
	}
	at := message.Summary().At.UTC()
	p.mu.Lock()
	defer p.mu.Unlock()
	if first {
		p.first = at
	}
	p.last = at
}
