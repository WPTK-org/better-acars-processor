package app

import (
	"bufio"
	"bytes"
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
// start.
type recSegment struct {
	start    int64
	raw, ann string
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
	slices.SortFunc(segs, func(a, b recSegment) int { return int(a.start - b.start) })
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
// end yet, which the recorder is writing, is left out. Nothing of a line is
// kept or logged here.
func scanRecording(ctx context.Context, segs []recSegment, annotations bool, fn func(seq int64, line []byte, ann Annotations) bool) error {
	for _, s := range segs {
		var ann map[int64]Annotations
		if annotations {
			ann = segmentAnnotations(s.ann)
		}
		f, err := os.Open(s.raw) //nolint:gosec // a file of the recording folder
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// Deleted by the recorder, which keeps to its cap.
				continue
			}
			return errors.New("the recording cannot be read")
		}
		more, err := scanSegment(ctx, f, s.start, ann, fn)
		_ = f.Close()
		if err != nil || !more {
			return err
		}
	}
	return nil
}

func scanSegment(ctx context.Context, f *os.File, start int64, ann map[int64]Annotations, fn func(int64, []byte, Annotations) bool) (more bool, err error) {
	r := bufio.NewReaderSize(f, 256<<10)
	for seq := start; ; seq++ {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		line, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			// Longer than the buffer: skipped, but numbered.
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = r.ReadSlice('\n')
			}
			if err != nil {
				return true, nil
			}
			continue
		}
		if err != nil {
			return true, nil
		}
		if text := bytes.TrimSpace(line); len(text) > 0 && len(text) <= MaxLineBytes {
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
// shortcut: the range is read twice (here and when the lines are sent), and a
// range by time decodes each line both times; keep an index of the segments'
// times if recordings of gigabytes are replayed by time often.
func planRecording(ctx context.Context, dir string, rng recRange) (*recPlan, error) {
	p := &recPlan{segs: recordingSegments(dir), rng: rng}
	matches := 0
	if err := scanRecording(ctx, p.segs, false, func(_ int64, line []byte, _ Annotations) bool {
		if p.selects(line) {
			matches++
		}
		return true
	}); err != nil {
		return nil, err
	}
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
// object to a line, and notes the times of the first and the last when mark is
// set.
func (p *recPlan) feed(ctx context.Context, w io.Writer, mark bool) error {
	out := bufio.NewWriterSize(w, 64<<10)
	matched, written := 0, 0
	err := scanRecording(ctx, p.segs, true, func(seq int64, line []byte, ann Annotations) bool {
		if !p.selects(line) {
			return true
		}
		matched++
		if matched <= p.skip {
			return true
		}
		if mark && (written == 0 || written == p.want-1) {
			p.note(line, written == 0)
		}
		data, err := json.Marshal(RawLine{Seq: seq, Line: line, Ann: ann})
		if err == nil {
			_, err = out.Write(append(data, '\n'))
		}
		if err != nil {
			return false
		}
		written++
		return written < p.want
	})
	if err != nil {
		return err
	}
	if written < p.want {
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
