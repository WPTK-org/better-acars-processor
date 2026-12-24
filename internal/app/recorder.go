package app

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// The recording keeps raw lines in segments, in a private folder beside the
// config file. A segment is a pair of files named by the number of its first
// line: raw-<seq>.jsonl holds the lines as received, one per line, which -replay
// reads as it is, and ann-<seq>.jsonl what the annotators added to them. Beside a
// closed one, count-<seq>.json says how many lines it has.
//
// A segment holds the lines numbered start to start+lines-1 and no others: a
// line that was not recorded (standard input, or a pause) closes the segment, so
// which lines a recording holds is known from the segments.
//
// What is recorded is real radio traffic: no line, nor any part of one, is ever
// logged or put in an error.
const (
	// A segment, raw and annotations together, is closed at this size, or at a
	// quarter of the cap when that is smaller.
	recordingSegmentBytes = 8 << 20
	// Recording pauses while less than this is free on the disk.
	minFreeBytes = 1 << 30
	// How often the free space is read, and how long a failed write waits.
	freeCheckEvery = 5 * time.Second
	retryEvery     = 10 * time.Second

	// highWaterName holds the number of the last line the Host numbered, so that
	// numbers go on after a restart even when the last lines were not recorded.
	highWaterName = "high-water"

	pausedLowDisk = "less than 1 GiB is free on the disk"
	pausedRetry   = "the last write failed; the next message will try again"
	pausedFailed  = "the recording cannot be written (the folder or the disk is not available)"
	pausedFull    = "old parts of the recording cannot be deleted, and it is at its size limit"
)

// segmentBytes is the size of a segment, a variable so that tests need not write
// megabytes.
var segmentBytes int64 = recordingSegmentBytes

// diskFree is how much a program may write in the folder's file system, replaced
// by tests.
var diskFree = freeBytes

var (
	rawNameRE = regexp.MustCompile(`^raw-(\d{12})\.jsonl$`)
	annNameRE = regexp.MustCompile(`^ann-(\d{12})\.jsonl$`)
	// Beside a pair that is closed, so that a start need not read it: see segmentCount.
	countNameRE = regexp.MustCompile(`^count-(\d{12})\.json$`)
)

func rawName(start int64) string { return fmt.Sprintf("raw-%012d.jsonl", start) }
func annName(start int64) string { return fmt.Sprintf("ann-%012d.jsonl", start) }

func countName(start int64) string { return fmt.Sprintf("count-%012d.json", start) }

// segment is one pair of files. start is the number of the first line in it.
type segment struct {
	start    int64
	rawBytes int64
	annBytes int64
	lines    int
	from, to time.Time
	// The source and tag of the latest marker written to the open segment, and
	// whether there is one: the first line of a segment always has a marker.
	source, tag string
	marked      bool
	// Set when it could not be deleted: it is not tried again before.
	retryAt time.Time
}

func (s *segment) size() int64 { return s.rawBytes + s.annBytes }

// recorder writes the lines. Its folder holds nothing but its segments.
type recorder struct {
	mu       sync.Mutex
	dir      string
	capBytes int64
	segBytes int64
	free     func(dir string) (uint64, error)
	remove   func(path string) error
	now      func() time.Time

	// Oldest first. The last one is the open one when raw is not nil.
	segs []*segment
	raw  *os.File
	ann  *os.File
	// What the folder holds is not read yet, or no longer true: nothing is recorded
	// until open has worked.
	unread bool
	// The lines numbered before this are of a folder that is no longer there.
	first int64

	nextCheck time.Time
	lowDisk   bool
	// Segments that cannot be deleted keep the folder over the cap.
	full bool
	// A write failed: nothing is tried again before retryAt.
	failure string
	retryAt time.Time
	annWarn bool
}

// openRecorder opens the folder, makes it if need be, and applies the cap to
// what is there. nextSeq is the number the next line should have, after every
// line the folder holds. A segment left from an earlier process is never
// appended to: the next line starts a new one.
func openRecorder(dir string, capBytes, segBytes int64) (r *recorder, nextSeq int64, err error) {
	r = &recorder{dir: dir, capBytes: capBytes, segBytes: max(segBytes, 1), free: diskFree, remove: removeRegular, now: time.Now}
	if nextSeq, err = r.open(); err != nil {
		return nil, 0, err
	}
	return r, nextSeq, nil
}

// open is openRecorder for a recorder that has nothing open: at a start, and when
// the folder is another one than it was.
func (r *recorder) open() (nextSeq int64, err error) {
	r.lose()
	// Only the folder itself is checked for a link. Its parent is the config
	// folder, which is trusted: the owner made it, and the config file and the
	// database are in it, so a link there is the owner's own doing.
	if info, statErr := os.Lstat(r.dir); statErr == nil && info.Mode()&fs.ModeSymlink != 0 {
		return 0, errors.New("the recording folder is a symbolic link, which is not recorded into")
	}
	if err := core.MkdirPrivate(r.dir); err != nil {
		return 0, fmt.Errorf("unable to make the recording folder private: %w", err)
	}
	segs, err := readSegments(r.dir, true)
	if err != nil {
		return 0, err
	}
	r.segs, r.unread = segs, false
	if last := len(r.segs) - 1; last >= 0 {
		nextSeq = r.segs[last].start + int64(r.segs[last].lines)
	}
	// shortcut: the high-water mark is written when the recording is closed, so
	// a crash loses the lines numbered after the last recorded one; the numbers
	// still never repeat a recorded line's.
	nextSeq = max(nextSeq, readHighWater(r.dir)+1)
	// Nothing is open yet, so every segment may go.
	r.enforce(true)
	return nextSeq, nil
}

// lose forgets what the folder held, until open reads it.
func (r *recorder) lose() { r.segs, r.full, r.unread = nil, false, true }

// startOver opens the recording anew when the folder no longer holds it: someone
// deleted or moved it, or put an older one there. It then returns the number that the
// next line must have at least, and 0 otherwise. It is called before a line gets its
// number, because an older recording may hold that number already.
// shortcut: the folder is read while the feed waits. With the counts that takes no
// time; a large recording of an earlier version, or one that was copied without its
// times, takes as long as it takes to read.
func (r *recorder) startOver() (nextSeq int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if now.Before(r.retryAt) {
		return 0
	}
	checked := r.checkFree(now)
	if r.lowDisk {
		return 0
	}
	if !r.unread {
		if !checked && (r.raw != nil || r.full) {
			return 0
		}
		if !r.gone() && !r.others() {
			return 0
		}
	}
	r.closeCurrent()
	next, err := r.open()
	if err != nil {
		r.fail(err)
		return 0
	}
	r.first = next
	log.Warn(core.Attention("the recording folder does not hold what was being recorded: it was deleted, moved or put back, and is read again"))
	return next
}

// others tells whether the folder holds a segment that is not known, which was put
// there while this ran.
func (r *recorder) others() bool {
	return slices.ContainsFunc(recordingSegments(r.dir), func(there recSegment) bool {
		if slices.ContainsFunc(r.segs, func(s *segment) bool { return s.start == there.start }) {
			return false
		}
		info, err := os.Lstat(there.raw)
		return err == nil && info.Size() > 0
	})
}

// gone tells whether the newest segment is no longer in the folder: the folder or the
// file is not there or cannot be looked at, or it is another file with the same name.
func (r *recorder) gone() bool {
	folder, err := os.Lstat(r.dir)
	if err != nil || !folder.IsDir() {
		return true
	}
	if len(r.segs) == 0 {
		return false
	}
	last := r.segs[len(r.segs)-1]
	newest, err := os.Lstat(filepath.Join(r.dir, rawName(last.start)))
	if err != nil {
		return true
	}
	if r.raw == nil {
		return newest.Size() != last.rawBytes
	}
	open, err := r.raw.Stat()
	return err == nil && !os.SameFile(open, newest)
}

// readSegments is the segments a folder holds, oldest first. With clean, a
// segment with no line and a sidecar of nothing are deleted. The times of a
// segment are those of its first and its last complete line. The newest segment is
// always read, because the numbers go on from its last line. Of the others only
// those are read whose count is not there or not of this file, and it is then written.
func readSegments(dir string, clean bool) ([]*segment, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("unable to read the recording folder: %w", err)
	}
	raws := map[int64]fs.FileInfo{}
	var newest int64
	for _, e := range entries {
		if m := rawNameRE.FindStringSubmatch(e.Name()); m != nil && e.Type().IsRegular() {
			start, _ := strconv.ParseInt(m[1], 10, 64)
			// Not the entry's own: on Windows that may be an old one.
			info, err := os.Lstat(filepath.Join(dir, e.Name()))
			if err != nil {
				return nil, err
			}
			if raws[start] = info; info.Size() > 0 {
				newest = max(newest, start)
			}
		}
	}
	have := map[int64]*segment{}
	for start, info := range raws {
		if start != newest {
			if s := readCount(dir, start, info); s != nil {
				have[start] = s
				continue
			}
		}
		path := filepath.Join(dir, rawName(start))
		lines, err := countLines(path)
		if err != nil {
			return nil, fmt.Errorf("unable to read %s: %w", rawName(start), err)
		}
		if lines == 0 {
			// Nothing was written to it: it is not a segment.
			if clean {
				_ = removeRegular(path)
			}
			continue
		}
		from, to := lineTimes(path, info.ModTime())
		have[start] = &segment{start: start, rawBytes: info.Size(), lines: lines, from: from, to: to}
		if start != newest {
			have[start].writeCount(dir, info)
		}
	}
	for _, e := range entries {
		if m := annNameRE.FindStringSubmatch(e.Name()); m != nil && e.Type().IsRegular() {
			start, _ := strconv.ParseInt(m[1], 10, 64)
			if s := have[start]; s != nil {
				if info, err := e.Info(); err == nil {
					s.annBytes = info.Size()
				}
			} else if clean {
				// A sidecar of nothing.
				_ = removeRegular(filepath.Join(dir, e.Name()))
			}
		} else if m := countNameRE.FindStringSubmatch(e.Name()); m != nil && clean {
			if start, _ := strconv.ParseInt(m[1], 10, 64); have[start] == nil {
				_ = removeRegular(filepath.Join(dir, e.Name()))
			}
		}
	}
	segs := make([]*segment, 0, len(have))
	for _, s := range have {
		segs = append(segs, s)
	}
	slices.SortFunc(segs, func(a, b *segment) int { return cmp.Compare(a.start, b.start) })
	return segs, nil
}

// segmentCount is what the file beside a segment says of it: the size and the time
// of change its raw file had when it was counted, and what was counted. For a raw
// file with another size or time it says nothing. Nor does a file that a crash cut
// short, which is not JSON any more. The segment is then counted again.
type segmentCount struct {
	Bytes    int64     `json:"bytes"`
	Modified time.Time `json:"modified"`
	Lines    int       `json:"lines"`
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
}

// readCount is the segment that starts at start as its count says it is, or nil when
// there is none for its raw file, which info is of.
func readCount(dir string, start int64, info fs.FileInfo) *segment {
	path := filepath.Join(dir, countName(start))
	if there, err := os.Lstat(path); err != nil || !there.Mode().IsRegular() || there.Size() > 1<<10 {
		return nil
	}
	data, err := os.ReadFile(path) //nolint:gosec // a file of the recording folder
	if err != nil {
		return nil
	}
	var c segmentCount
	if json.Unmarshal(data, &c) != nil || c.Lines <= 0 || c.Bytes != info.Size() || !c.Modified.Equal(info.ModTime()) {
		return nil
	}
	return &segment{start: start, rawBytes: c.Bytes, lines: c.Lines, from: c.From, to: c.To}
}

// writeCount keeps the count of s, whose raw file info is of. It is best effort: a
// segment without one is counted at the next start.
func (s *segment) writeCount(dir string, info fs.FileInfo) {
	path := filepath.Join(dir, countName(s.start))
	data, err := json.Marshal(segmentCount{Bytes: info.Size(), Modified: info.ModTime(), Lines: s.lines, From: s.from, To: s.to})
	if err != nil || core.CreatePrivateFile(path) != nil {
		return
	}
	if there, err := os.Lstat(path); err != nil || !there.Mode().IsRegular() {
		return
	}
	_ = os.WriteFile(path, data, 0o600)
}

// maxLineBytes is the longest line a time is read from. A source's line is no
// longer than MaxLineBytes, but was once up to this.
const maxLineBytes = 1 << 20

// lineTimes are the times of the first and of the last complete line of a
// segment file that says one, as the lines say them. Lines that do not decode
// or carry no time are stepped over, within the windows read: the start of the
// file and its end, never the whole file. A segment in which no line has a time
// takes fileTime, the file's own, for both.
func lineTimes(path string, fileTime time.Time) (first, last time.Time) {
	f, err := os.Open(path) //nolint:gosec // a file of the recording folder
	if err != nil {
		return fileTime, fileTime
	}
	defer func() { _ = f.Close() }()
	head, err := io.ReadAll(io.LimitReader(f, maxLineBytes+1))
	if err != nil {
		return fileTime, fileTime
	}
	// The piece after the last newline is a part of a line, or nothing.
	lines := bytes.Split(head, []byte{'\n'})
	for _, line := range lines[:len(lines)-1] {
		if first = timeOf(line); !first.IsZero() {
			break
		}
	}
	if info, err := f.Stat(); err == nil {
		// shortcut: a window of 2 MiB at the end; a last line with a time that is
		// further from the end than that counts for nothing, a larger window when
		// lines are ever longer.
		window := min(info.Size(), 2*maxLineBytes+2)
		tail := make([]byte, window)
		if _, err := f.ReadAt(tail, info.Size()-window); err == nil || errors.Is(err, io.EOF) {
			lines := bytes.Split(tail, []byte{'\n'})
			lines = lines[:len(lines)-1]
			if window < info.Size() && len(lines) > 0 {
				// The window starts inside a line.
				lines = lines[1:]
			}
			for i := len(lines) - 1; i >= 0; i-- {
				if last = timeOf(lines[i]); !last.IsZero() {
					break
				}
			}
		}
	}
	switch {
	case first.IsZero() && last.IsZero():
		return fileTime, fileTime
	case first.IsZero():
		first = last
	case last.IsZero():
		last = first
	}
	return first, last
}

// timeOf is the time a line says it was received, zero when it says none.
func timeOf(line []byte) time.Time {
	message, err := DecodeLine(line)
	if err != nil {
		return time.Time{}
	}
	return message.Summary().At
}

var errNotRegular = errors.New("not a regular file")

// removeRegular removes a regular file and nothing else: not a directory, not a
// link. The recording's parent folder is trusted, as is the config folder.
func removeRegular(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errNotRegular
	}
	return os.Remove(path)
}

// readHighWater is the number the last close saved, 0 when there is none.
func readHighWater(dir string) int64 {
	path := filepath.Join(dir, highWaterName)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return 0
	}
	data, err := os.ReadFile(path) //nolint:gosec // a file of the recording folder
	if err != nil || len(data) > 32 {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// saveHighWater keeps seq, the last number the Host gave, as the high-water mark.
func (r *recorder) saveHighWater(seq int64) {
	if seq <= 0 {
		return
	}
	path := filepath.Join(r.dir, highWaterName)
	if err := core.CreatePrivateFile(path); err != nil {
		return
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return
	}
	_ = os.WriteFile(path, []byte(strconv.FormatInt(seq, 10)), 0o600)
}

// countLines is how many lines a file holds.
func countLines(path string) (int, error) {
	f, err := os.Open(path) //nolint:gosec // a file of the recording folder
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 1<<20)
	var n int
	endsNL := true
	for {
		k, err := f.Read(buf)
		chunk := buf[:k]
		n += bytes.Count(chunk, []byte{'\n'})
		if k > 0 {
			endsNL = bytes.HasSuffix(chunk, []byte{'\n'})
		}
		if errors.Is(err, io.EOF) {
			if !endsNL {
				n++
			}
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}

// checkFree reads the free space unless it was read in the last few seconds, and
// tells whether it did. Callers hold the lock.
func (r *recorder) checkFree(now time.Time) bool {
	if now.Before(r.nextCheck) {
		return false
	}
	r.nextCheck = now.Add(freeCheckEvery)
	// A disk that cannot be asked is taken to have room.
	free, err := r.free(r.dir)
	r.lowDisk = err == nil && free < minFreeBytes
	return true
}

// recordFrom writes line, numbered seq and received at from the source called
// source with tag, and reports whether it did. A recording that is paused, or
// cannot be written, writes nothing.
//
// The raw file holds the lines as the decoder gave them. Which source and tag a
// line had is in the sidecar, as a marker written when they differ from those of
// the line before it in the segment, and for the first line of a segment, so
// that a replay gives each line the source it had live.
func (r *recorder) recordFrom(seq int64, at time.Time, line []byte, source, tag string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if now.Before(r.retryAt) {
		r.closeCurrent()
		return false
	}
	r.checkFree(now)
	if r.lowDisk {
		r.closeCurrent()
		return false
	}
	if r.full {
		r.closeCurrent()
		if r.enforce(false); r.full {
			return false
		}
	}
	need := int64(len(line)) + 1
	// The marker that is written before the line counts toward the segment's size.
	withMarker := need
	if cur := r.current(); cur == nil || !cur.marked || cur.source != source || cur.tag != tag {
		withMarker += int64(len(markerOf(seq, source, tag)))
	}
	if cur := r.current(); cur != nil {
		// A line was not recorded since the last one, or the segment is full.
		if seq != cur.start+int64(cur.lines) || (cur.lines > 0 && cur.size()+withMarker > r.segBytes) {
			r.closeCurrent()
		}
	}
	if r.unread {
		// The next line opens the folder first.
		return false
	}
	if r.raw == nil {
		if err := r.openSegment(seq, at); err != nil {
			r.fail(err)
			return false
		}
	}
	cur := r.current()
	if !cur.marked || cur.source != source || cur.tag != tag {
		if err := r.mark(cur, seq, source, tag); err != nil {
			// A part of a marker may be in the file now: the next segment starts clean.
			r.settleSize(cur)
			r.closeCurrent()
			r.fail(err)
			return false
		}
	}
	buf := make([]byte, 0, need)
	buf = append(append(buf, line...), '\n')
	if _, err := r.raw.Write(buf); err != nil {
		// A part of a line may be in the file now, which the count does not have;
		// the next segment starts clean.
		r.settleSize(cur)
		r.closeCurrent()
		r.fail(err)
		return false
	}
	if cur.lines == 0 {
		cur.from = at
	}
	cur.lines++
	cur.rawBytes += need
	cur.to = at
	r.failure = ""
	r.enforce(false)
	return true
}

// mark writes the marker of the line numbered seq to the open segment s: the
// source and the tag it came from, which are those of every line after it up to
// the next marker. A marker for a line that then is not written is harmless: the
// reader looks at markers only for lines it has.
func (r *recorder) mark(s *segment, seq int64, source, tag string) error {
	data := markerOf(seq, source, tag)
	if _, err := r.ann.Write(data); err != nil {
		return err
	}
	s.annBytes += int64(len(data))
	s.marked, s.source, s.tag = true, source, tag
	return nil
}

// annotate writes what the annotators added to the line numbered seq, which
// record has written. It is best effort: the raw line is what a replay needs.
func (r *recorder) annotate(seq int64, by Annotations) {
	data, err := json.Marshal(struct {
		Seq int64       `json:"seq"`
		By  Annotations `json:"by"`
	}{seq, by})
	if err != nil {
		return
	}
	data = append(data, '\n')
	r.mu.Lock()
	defer r.mu.Unlock()
	if seq < r.first {
		// Another line has that number in the folder that is there now.
		return
	}
	i := slices.IndexFunc(r.segs, func(s *segment) bool { return s.start <= seq && seq < s.start+int64(s.lines) })
	if i < 0 {
		// Not a line of this recording: not recorded, or its segment is gone.
		return
	}
	s := r.segs[i]
	f := r.ann
	if s != r.current() {
		// The segment was closed before its lines were annotated.
		var err error
		f, err = os.OpenFile(filepath.Join(r.dir, annName(s.start)), os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // a file of the recording folder
		if err != nil {
			return
		}
		defer func() { _ = f.Close() }()
	}
	if _, err := f.Write(data); err != nil {
		if !r.annWarn {
			r.annWarn = true
			log.Warn(core.Attention("unable to write to the recording's annotations: %v", err))
		}
		r.settleSize(s)
		if s == r.current() {
			// A part of a line may be in the file now, and the next marker would be lost
			// in it: the next segment starts clean.
			r.closeCurrent()
		}
		return
	}
	s.annBytes += int64(len(data))
	r.enforce(false)
}

// settleSize sets the byte counts of s from its files, after a write that failed
// may have written a part: the cap is applied to what is on the disk. A file that
// cannot be read keeps its count.
func (r *recorder) settleSize(s *segment) {
	if info, err := os.Stat(filepath.Join(r.dir, rawName(s.start))); err == nil {
		s.rawBytes = info.Size()
	}
	if info, err := os.Stat(filepath.Join(r.dir, annName(s.start))); err == nil {
		s.annBytes = info.Size()
	}
}

// current is the open segment, nil when none is.
func (r *recorder) current() *segment {
	if r.raw == nil {
		return nil
	}
	return r.segs[len(r.segs)-1]
}

// openSegment starts a segment whose first line is numbered seq. Both files are
// made private before anything is written to them.
func (r *recorder) openSegment(seq int64, at time.Time) (err error) {
	rawPath, annPath := filepath.Join(r.dir, rawName(seq)), filepath.Join(r.dir, annName(seq))
	// A file that is there is not this segment's: nothing is appended to it.
	for _, p := range []string{rawPath, annPath} {
		if _, err := os.Lstat(p); err == nil {
			return fmt.Errorf("%s is already in the recording folder", filepath.Base(p))
		}
	}
	defer func() {
		if err != nil {
			for _, p := range []string{rawPath, annPath} {
				_ = removeRegular(p)
			}
		}
	}()
	for _, p := range []string{rawPath, annPath} {
		if err := core.CreatePrivateFile(p); err != nil {
			return err
		}
	}
	raw, err := os.OpenFile(rawPath, os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // a file of the recording folder
	if err != nil {
		return err
	}
	ann, err := os.OpenFile(annPath, os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // a file of the recording folder
	if err != nil {
		_ = raw.Close()
		return err
	}
	r.raw, r.ann = raw, ann
	r.segs = append(r.segs, &segment{start: seq, from: at, to: at})
	return nil
}

// closeCurrent closes the open segment, which stays in the list, and keeps its count.
// When it is no longer in the folder, nothing there is touched.
func (r *recorder) closeCurrent() {
	if r.raw == nil {
		return
	}
	gone := r.gone()
	_ = r.raw.Close()
	_ = r.ann.Close()
	r.raw, r.ann = nil, nil
	if gone {
		r.lose()
		return
	}
	if s := r.segs[len(r.segs)-1]; s.lines == 0 {
		// Nothing was written to it, and a later segment may take its name.
		for _, name := range []string{rawName(s.start), annName(s.start)} {
			_ = removeRegular(filepath.Join(r.dir, name))
		}
		r.segs = r.segs[:len(r.segs)-1]
	} else if info, err := os.Lstat(filepath.Join(r.dir, rawName(s.start))); err == nil && info.Mode().IsRegular() && info.Size() == s.rawBytes {
		s.writeCount(r.dir, info)
	}
}

// fail notes that the folder could not be written. The error is logged, with
// the file's name at most and never a line.
func (r *recorder) fail(err error) {
	if r.failure == "" {
		log.Error(core.Attention("unable to write the recording, trying again in %s: %v", retryEvery, err))
	}
	r.failure = pausedFailed
	r.retryAt = r.now().Add(retryEvery)
}

// enforce deletes the oldest segments, closed first, while the folder holds
// more than the cap. The open segment is never deleted, and with allGone nothing
// is open. A segment that cannot be deleted, because a scanner has it open or the
// folder's mode was changed, is left for retryEvery and the next one goes instead.
// When such segments keep the folder more than a segment over the cap, it is full.
func (r *recorder) enforce(allGone bool) {
	keep := 1
	if allGone {
		keep = 0
	}
	var total int64
	for _, s := range r.segs {
		total += s.size()
	}
	now := r.now()
	for i := 0; total > r.capBytes && i < len(r.segs)-keep; {
		s := r.segs[i]
		if now.Before(s.retryAt) {
			i++
			continue
		}
		total -= s.size()
		if err := r.drop(s); err != nil {
			total += s.size()
			if !r.stuck() {
				log.Warn(core.Attention("unable to delete an old part of the recording, trying again every %s: %v", retryEvery, err))
			}
			s.retryAt = now.Add(retryEvery)
			i++
			continue
		}
		r.segs = slices.Delete(r.segs, i, i+1)
	}
	r.full = total > r.capBytes+r.segBytes && r.stuck()
}

// stuck tells whether a segment could not be deleted and is still there.
func (r *recorder) stuck() bool {
	return slices.ContainsFunc(r.segs, func(s *segment) bool { return !s.retryAt.IsZero() })
}

// drop deletes the files of s. Something that is not a file is not the
// recording's: it is left, and the segment is forgotten. After an error s says what
// is still there.
func (r *recorder) drop(s *segment) error {
	remove := func(name string) error {
		err := r.remove(filepath.Join(r.dir, name))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotRegular) {
			return nil
		}
		return err
	}
	if err := remove(rawName(s.start)); err != nil {
		return err
	}
	s.rawBytes, s.lines = 0, 0
	if err := remove(countName(s.start)); err != nil {
		return err
	}
	return remove(annName(s.start))
}

// close closes the open segment, and keeps last as the number to go on from.
func (r *recorder) close(last int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closeCurrent()
	if r.unread || r.gone() {
		// It would be written into a new folder, or into another recording's.
		return
	}
	r.saveHighWater(last)
}

// paused is why nothing is being recorded, or "".
func (r *recorder) paused() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	// On a quiet feed no line comes to look again.
	if r.lowDisk {
		r.checkFree(now)
	}
	switch {
	case r.lowDisk:
		return pausedLowDisk
	case r.full:
		return pausedFull
	case r.failure != "" && now.Before(r.retryAt):
		return r.failure
	case r.failure != "":
		return pausedRetry
	}
	return ""
}

// totals are the lines and bytes the folder holds, and when the first and the
// last of them were received.
func (r *recorder) totals() (lines int, size int64, from, to time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return totalsOf(r.segs)
}

func totalsOf(segs []*segment) (lines int, size int64, from, to time.Time) {
	for _, s := range segs {
		lines += s.lines
		size += s.size()
		if s.lines > 0 {
			if from.IsZero() {
				from = s.from
			}
			if !s.to.IsZero() {
				to = s.to
			}
		}
	}
	// A segment's times may be out of order; the span never runs backwards.
	if to.Before(from) {
		to = from
	}
	return lines, size, from, to
}

// optionsHash is the sha256 of a module's options as JSON with its keys sorted, so
// that the same options always give the same hash. Settings tagged secret are
// left out: a hash must not let a reader of the recording check a guess at a
// key, and a changed key does not change what a module adds.
func optionsHash(options any) string {
	data, err := json.Marshal(options)
	if err != nil {
		return ""
	}
	var generic any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return ""
	}
	dropKeys(generic, secretKeys(reflect.TypeOf(options), map[reflect.Type]bool{}, map[string]bool{}))
	// Maps are written with their keys sorted.
	sorted, err := json.Marshal(generic)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(sorted)
	return hex.EncodeToString(sum[:])
}

// secretKeys are the JSON names of the settings tagged secret in t and what it
// holds. A name is dropped at every depth, which may drop a little more than the
// secret, and never less.
func secretKeys(t reflect.Type, seen map[reflect.Type]bool, into map[string]bool) map[string]bool {
	for t != nil && (t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map) {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct || seen[t] {
		return into
	}
	seen[t] = true
	for i := range t.NumField() {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = field.Name
		}
		if field.Tag.Get("secret") == "true" {
			into[name] = true
			continue
		}
		secretKeys(field.Type, seen, into)
	}
	return into
}

// dropKeys removes the named keys from a decoded JSON value, at every depth.
func dropKeys(v any, names map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			if names[k] {
				delete(v, k)
				continue
			}
			dropKeys(child, names)
		}
	case []any:
		for _, child := range v {
			dropKeys(child, names)
		}
	}
}

// configDir is the folder of the config file, where the Host keeps its own files.
func (h *Host) configDir() string {
	if h.opts.ConfigDir != "" {
		return h.opts.ConfigDir
	}
	return filepath.Dir(core.ConfigFilePath)
}

// recordingDir is the recording's folder. It is beside the config, and no
// setting can point it anywhere else.
func (h *Host) recordingDir() string { return filepath.Join(h.configDir(), config.RecordingFolder) }

// markerOf is the line of the sidecar that gives the source and the tag of the
// lines from seq on.
func markerOf(seq int64, source, tag string) []byte {
	// Marshaling a number and two strings cannot fail.
	data, _ := json.Marshal(struct {
		Seq    int64  `json:"seq"`
		Source string `json:"src"`
		Tag    string `json:"tag"`
	}{seq, source, tag})
	return append(data, '\n')
}
