package app

import (
	"bytes"
	"io/fs"
	"maps"
	"os"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// The raw-line ring keeps the last lines the sources received, with what the
// annotators added to each, for the preview of a draft. It is memory only, is
// filled whether or not a recording is on, and belongs to the Host, so it
// outlives a run.
const (
	ringLines = 1000
	// A line may be 64 KiB, so the lines are bounded by size too.
	ringMaxBytes = 32 << 20
)

// Annotation is what one annotator module added to a line, and the hash of the
// options it ran with: a replay may use the fields only when the hash matches.
type Annotation struct {
	Hash   string         `json:"hash"`
	Fields map[string]any `json:"fields"`
}

// Annotations are the annotators' work on one line, by module name.
type Annotations map[string]Annotation

// RawLine is a line as a source received it. Seq is the Host's number for it,
// which only grows within a process. Source and Tag are the name and the tag of
// the connection it came from: a copy of a block is held with the copies from
// the same source, and a step can filter on the tag, so a replay needs both.
type RawLine struct {
	Seq    int64       `json:"seq"`
	At     time.Time   `json:"at"`
	Line   []byte      `json:"line"`
	Ann    Annotations `json:"ann,omitempty"`
	Source string      `json:"src,omitempty"`
	Tag    string      `json:"tag,omitempty"`
}

// rawRing is the lines, oldest first.
type rawRing struct {
	mu    sync.Mutex
	last  int64
	lines []RawLine
	bytes int
}

// add keeps a copy of line, received from the source called source with tag, and
// returns its number.
func (r *rawRing) add(at time.Time, line []byte, source, tag string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last++
	r.lines = append(r.lines, RawLine{Seq: r.last, At: at, Line: bytes.Clone(line), Source: source, Tag: tag})
	r.bytes += len(line)
	for len(r.lines) > ringLines || (r.bytes > ringMaxBytes && len(r.lines) > 1) {
		r.bytes -= len(r.lines[0].Line)
		r.lines[0] = RawLine{}
		r.lines = r.lines[1:]
	}
	return r.last
}

// atLeast makes the next number greater than seq, so that a recording's numbers
// go on from where the last process left them.
func (r *rawRing) atLeast(seq int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last = max(r.last, seq)
}

// find is the line numbered seq, or nil. Callers hold the lock. Annotations
// follow their line closely, so the search starts at the newest.
func (r *rawRing) find(seq int64) *RawLine {
	for i := len(r.lines) - 1; i >= 0; i-- {
		switch {
		case r.lines[i].Seq == seq:
			return &r.lines[i]
		case r.lines[i].Seq < seq:
			return nil
		}
	}
	return nil
}

// annotate attaches what the annotators added to a line. A line already gone
// from the ring is left alone.
func (r *rawRing) annotate(seq int64, by Annotations) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if line := r.find(seq); line != nil {
		line.Ann = by
	}
}

// lastSeq is the number of the newest line, 0 when there has been none.
func (r *rawRing) lastSeq() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
}

// Snapshot is the lines held, oldest first. The lines are shared, not copied:
// none is changed once it is in the ring.
func (r *rawRing) Snapshot() []RawLine {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RawLine, len(r.lines))
	for i, line := range r.lines {
		out[i] = line
		if line.Ann != nil {
			out[i].Ann = maps.Clone(line.Ann)
		}
	}
	return out
}

// stdinSource names the reader of standard input. What it reads is the owner's
// own file, not traffic, so it is never recorded.
const stdinSource = "stdin"

// Lines is what the Host keeps of the lines its runs receive: the ring, and the
// recording when it is on. It outlives a run, and a run takes it as a pointer.
// A nil *Lines keeps nothing, so a pipeline that has none (a replay) does not
// need to check.
type Lines struct {
	// add makes the number and the write one step, so that lines are written in
	// the order they are numbered. It is taken before mu.
	add  sync.Mutex
	ring rawRing

	mu  sync.RWMutex
	rec *recorder
	// What the setting asked for, and why there is no recorder when there should be.
	wanted  bool
	openErr string
	// What the folder holds when no recorder is open.
	kept keptFiles
}

// NewLines makes an empty ring and no recording.
func NewLines() *Lines { return &Lines{} }

// Add keeps a line as the source called source, with tag, received it, and
// returns its number, which only grows. The line is recorded when a recording is
// on, with the source and the tag.
func (l *Lines) Add(source, tag string, line []byte) int64 { return l.keep(source, tag, line, true) }

// AddUnrecorded keeps a line in the ring only: standard input, which is the
// owner's own file and not traffic.
func (l *Lines) AddUnrecorded(source, tag string, line []byte) int64 {
	return l.keep(source, tag, line, false)
}

func (l *Lines) keep(source, tag string, line []byte, record bool) int64 {
	if l == nil {
		return 0
	}
	l.add.Lock()
	defer l.add.Unlock()
	at := time.Now()
	if !record {
		return l.ring.add(at, line, source, tag)
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.rec == nil {
		return l.ring.add(at, line, source, tag)
	}
	// The folder decides the numbers, so it is looked at before one is given.
	if next := l.rec.startOver(); next > 0 {
		l.ring.atLeast(next - 1)
	}
	seq := l.ring.add(at, line, source, tag)
	l.rec.recordFrom(seq, at, line, source, tag)
	return seq
}

// Annotated keeps what the annotators added to the line numbered seq.
func (l *Lines) Annotated(seq int64, by Annotations) {
	if l == nil || seq == 0 || len(by) == 0 {
		return
	}
	l.ring.annotate(seq, by)
	l.mu.RLock()
	defer l.mu.RUnlock()
	// The recorder knows which lines it holds, so a line that left the ring
	// before its annotations came is still annotated, and one that was not
	// recorded has no entry made.
	if l.rec != nil {
		l.rec.annotate(seq, by)
	}
}

// Ring is the lines held in memory, oldest first.
func (l *Lines) Ring() []RawLine { return l.ring.Snapshot() }

// keptFiles is what the folder holds while nothing is recording into it.
type keptFiles struct {
	// dir is the folder these are the totals of.
	dir      string
	lines    int
	size     int64
	from, to time.Time
}

// Configure sets the recording: megabytes is Recording.KeepMegabytes, and 0 is
// off, which closes it and leaves what it recorded. The same folder and cap
// keep the recording that is open. A folder that cannot be used is logged and
// shown as the reason the recording is paused; it never stops the program.
func (l *Lines) Configure(dir string, megabytes int) {
	l.mu.Lock()
	capBytes := int64(max(megabytes, 0)) << 20
	l.wanted, l.openErr = capBytes > 0, ""
	if l.rec != nil && l.rec.dir == dir && l.rec.capBytes == capBytes {
		l.mu.Unlock()
		return
	}
	l.release()
	if capBytes == 0 {
		// What is kept is known when the recording just closed was of this
		// folder, or the folder was read before. Until another folder is read,
		// the status shows nothing of it rather than the totals of the last one.
		known := l.kept.dir == dir
		if !known {
			l.kept = keptFiles{dir: dir}
		}
		l.mu.Unlock()
		if !known {
			l.keepScanned(dir)
		}
		return
	}
	defer l.mu.Unlock()
	if l.kept.dir != dir {
		// Not this folder's: if it cannot be opened, the status shows nothing
		// kept, and a later turning off reads the folder.
		l.kept = keptFiles{}
	}
	rec, next, err := openRecorder(dir, capBytes, min(segmentBytes, capBytes/4))
	if err != nil {
		log.Error(core.Attention("recording is off: %v", err))
		l.openErr = pausedFailed
		return
	}
	l.rec = rec
	l.ring.atLeast(next - 1)
}

// keepScanned remembers what the folder holds of an earlier process's
// recording, read outside the lock, which a large folder would hold for long.
// A link is not read through, as openRecorder does not record into one.
func (l *Lines) keepScanned(dir string) {
	if info, err := os.Lstat(dir); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return
	}
	segs, err := readSegments(dir, false)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rec == nil && !l.wanted && l.kept.dir == dir {
		l.kept.lines, l.kept.size, l.kept.from, l.kept.to = totalsOf(segs)
	}
}

// release closes the recording, if there is one, and remembers what it holds.
// Callers hold the lock.
func (l *Lines) release() {
	if l.rec == nil {
		return
	}
	l.rec.close(l.ring.lastSeq())
	l.kept = keptFiles{dir: l.rec.dir}
	l.kept.lines, l.kept.size, l.kept.from, l.kept.to = l.rec.totals()
	l.rec = nil
}

// Close closes the recording.
func (l *Lines) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.release()
}

// Status is the recording as the status shows it. With the recording off it
// still says how much of an earlier one is kept.
func (l *Lines) Status() RecordingStatus {
	l.mu.RLock()
	defer l.mu.RUnlock()
	s := RecordingStatus{Enabled: l.wanted}
	if l.openErr != "" {
		reason := l.openErr
		s.Paused = &reason
	}
	lines, size, from, to := l.kept.lines, l.kept.size, l.kept.from, l.kept.to
	if l.rec != nil {
		if reason := l.rec.paused(); reason != "" {
			s.Paused = &reason
		}
		lines, size, from, to = l.rec.totals()
	}
	s.Lines, s.Bytes = lines, int(size)
	if !from.IsZero() {
		from, to := from.UTC(), to.UTC()
		s.From, s.To = &from, &to
	}
	return s
}
