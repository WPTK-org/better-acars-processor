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
	// shortcut: the history in memory grows with the file; prune it here if
	// very large files are replayed.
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
	err = ReadLines("replay", input, func(line []byte) { Ingest("replay", "", line, q, process) })
	// A block that waits for its longest copy has no clock to wait for here.
	q.Hold.Flush()
	writeTotals(out)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "error: unable to read all of the input:", err)
		return 1
	}
	return 0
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
const replayMaxLines = 100_000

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

// segmentAnnotations reads what the annotators added to the lines of a segment.
// A sidecar that cannot be read, or a line of it, is left out: the raw lines are
// what a replay needs.
func segmentAnnotations(path string) map[int64]Annotations {
	f, err := os.Open(path) //nolint:gosec // a file of the recording folder
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	by := map[int64]Annotations{}
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := readLine(r, maxChildLine)
		if err != nil {
			return by
		}
		var entry struct {
			Seq int64       `json:"seq"`
			By  Annotations `json:"by"`
		}
		if json.Unmarshal(line, &entry) == nil && entry.Seq > 0 && len(entry.By) > 0 {
			by[entry.Seq] = entry.By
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
// segment. A segment with more lines than the numbers before the next one starts
// cannot be numbered so, nor one whose sidecar names a line past its last, and
// such a segment is left out whole: left says how many lines that is.
func scanRecording(ctx context.Context, segs []recSegment, annotations bool, fn func(seq int64, line []byte, ann Annotations) bool) (left int, err error) {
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
		ann := segmentAnnotations(s.ann)
		n, err := countRecorded(f)
		if err == nil {
			_, err = f.Seek(0, io.SeekStart)
		}
		if err != nil {
			_ = f.Close()
			return left, errors.New("the recording cannot be read")
		}
		if !numberable(s, n, ann) {
			_ = f.Close()
			left += int(n) // #nosec G115 -- a count of lines in one file
			continue
		}
		if !annotations {
			ann = nil
		}
		more, err := scanSegment(ctx, f, s.start, ann, fn)
		_ = f.Close()
		if err != nil || !more {
			return left, err
		}
	}
	return left, nil
}

// numberable tells whether a segment of n lines can have its lines numbered from
// its start: it does not if it has more lines than numbers before the next
// segment starts, or if the sidecar holds the number of a line that the
// segment's lines do not reach, as when the recorder paused inside it. The
// newest segment has no next one, so only the sidecar can show it.
// shortcut: a gap with no annotation after it is not seen; the recorder should
// close a segment at a gap (#80).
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

func scanSegment(ctx context.Context, f *os.File, start int64, ann map[int64]Annotations, fn func(int64, []byte, Annotations) bool) (more bool, err error) {
	r := bufio.NewReaderSize(f, 256<<10)
	for seq := start; ; seq++ {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		line, ok := readRecorded(r)
		if !ok {
			return true, nil
		}
		// A blank line is numbered and left out.
		if len(line) > MaxLineBytes {
			if !fn(seq, line, nil) {
				return false, nil
			}
		} else if text := bytes.TrimSpace(line); len(text) > 0 {
			if !fn(seq, text, ann[seq]) {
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
	left, err := scanRecording(ctx, p.segs, false, func(_ int64, line []byte, _ Annotations) bool {
		if p.selects(line) {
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
	_, err := scanRecording(ctx, p.segs, true, func(seq int64, line []byte, ann Annotations) bool {
		if !p.selects(line) {
			return true
		}
		matched++
		if matched <= p.skip {
			return true
		}
		if written == 0 || written == p.want-1 {
			p.note(line, written == 0)
		}
		data, err := json.Marshal(RawLine{Seq: seq, Line: line, Ann: ann})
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
