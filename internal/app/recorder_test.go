package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// plenty is the free space of a disk with room to spare.
func plenty(string) (uint64, error) { return 100 << 30, nil }

// madeUp is a made-up ACARS line. Its length does not depend on n below 10000.
func madeUp(n int) string {
	return fmt.Sprintf(`{"timestamp":1760000000,"label":"H1","tail":"N%05d","flight":"XX%04d","text":"MADE UP %04d"}`, n, n, n)
}

// testRecorder opens a recorder in a folder of its own, with plenty of disk and a
// clock the test moves.
// markerSize is what the marker of the first line of a segment, with no source and
// no tag, adds to the segment: it counts towards the size of the segment and the
// cap like the rest.
const markerSize = int64(len(`{"seq":1,"src":"","tag":""}`)) + 1

// annotationLines are the lines of a sidecar that hold annotations: the markers of
// where lines came from are left out.
func annotationLines(data []byte) []string {
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.Contains(line, `"by"`) {
			out = append(out, line)
		}
	}
	return out
}

func testRecorder(t *testing.T, capBytes, segBytes int64) (r *recorder, dir string, clock *time.Time) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "recording")
	r, _, err := openRecorder(dir, capBytes, segBytes)
	if err != nil {
		t.Fatal(err)
	}
	r.free = plenty
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	t.Cleanup(func() { r.close(0) })
	return r, dir, &now
}

func names(t *testing.T, dir string) (raw, ann []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		switch {
		case rawNameRE.MatchString(e.Name()):
			raw = append(raw, e.Name())
		case annNameRE.MatchString(e.Name()):
			ann = append(ann, e.Name())
		case e.Name() == highWaterName, countNameRE.MatchString(e.Name()):
		default:
			t.Errorf("an unexpected file in the recording folder: %s", e.Name())
		}
	}
	return raw, ann
}

// folderBytes is what the folder holds of the recording: the counts, some 200 bytes
// for each 8 MiB, do not count towards the cap.
func folderBytes(t *testing.T, dir string) (total int64) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if countNameRE.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		total += info.Size()
	}
	return total
}

// Three segments of lines with a cap of two leave two pairs, the newest, and the
// folder holds no more than the cap.
func TestRecorderRotatesAndCaps(t *testing.T) {
	size := int64(len(madeUp(1)) + 1)
	seg := 3*size + markerSize
	r, dir, _ := testRecorder(t, 2*seg, seg)
	for i := 1; i <= 9; i++ {
		if !r.record(int64(i), time.Now(), []byte(madeUp(i))) {
			t.Fatalf("line %d was not recorded", i)
		}
	}
	raw, ann := names(t, dir)
	if want := []string{rawName(4), rawName(7)}; !slices.Equal(raw, want) {
		t.Errorf("segments %v, want %v", raw, want)
	}
	if want := []string{annName(4), annName(7)}; !slices.Equal(ann, want) {
		t.Errorf("sidecars %v, want %v", ann, want)
	}
	if got := folderBytes(t, dir); got > 2*seg {
		t.Errorf("the folder holds %d bytes, over the cap of %d", got, 2*seg)
	}
	lines, bytes, _, _ := r.totals()
	if lines != 6 || bytes != 2*seg {
		t.Errorf("totals: %d lines, %d bytes", lines, bytes)
	}
	// A segment is the lines as received, one each, the way -replay reads them.
	data, err := os.ReadFile(filepath.Join(dir, rawName(4)))
	if err != nil {
		t.Fatal(err)
	}
	if want := madeUp(4) + "\n" + madeUp(5) + "\n" + madeUp(6) + "\n"; string(data) != want {
		t.Errorf("segment 4:\n%s", data)
	}
	// One more line makes a third segment, and the oldest goes.
	r.record(10, time.Now(), []byte(madeUp(10)))
	if raw, _ := names(t, dir); !slices.Equal(raw, []string{rawName(7), rawName(10)}) {
		t.Errorf("after line 10: %v", raw)
	}
}

// The marker that is written before a line counts toward the size of its
// segment: a line that fits only without its marker starts the next segment.
func TestRecorderCountsTheMarkerInTheSegmentSize(t *testing.T) {
	size := int64(len(madeUp(1)) + 1)
	marker := int64(len(markerOf(1, "a", "")))
	// Room for two lines and the first marker, and one byte short of the second.
	seg := 2*size + 2*marker - 1
	r, dir, _ := testRecorder(t, 100*seg, seg)
	for i, source := range []string{"a", "b"} {
		if !r.recordFrom(int64(i+1), time.Now(), []byte(madeUp(i+1)), source, "") {
			t.Fatalf("line %d was not recorded", i+1)
		}
	}
	if raw, _ := names(t, dir); !slices.Equal(raw, []string{rawName(1), rawName(2)}) {
		t.Errorf("segments %v, want one each", raw)
	}
}

// A line whose annotations arrive after its segment was closed still gets its
// entry, in its own segment's sidecar.
func TestRecorderSidecarOfClosedSegment(t *testing.T) {
	size := int64(len(madeUp(1)) + 1)
	r, dir, _ := testRecorder(t, 100*size, 2*size+markerSize)
	for i := 1; i <= 3; i++ {
		r.record(int64(i), time.Now(), []byte(madeUp(i)))
	}
	by := Annotations{"LabelAnnotator": {Hash: "h", Fields: map[string]any{"x": "y"}}}
	r.annotate(1, by)
	r.annotate(3, by)
	for start, seq := range map[int64]int64{1: 1, 3: 3} {
		data, err := os.ReadFile(filepath.Join(dir, annName(start)))
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Seq int64
			By  Annotations
		}
		entries := annotationLines(data)
		if len(entries) != 1 {
			t.Fatalf("sidecar %d: %q", start, data)
		}
		if err := json.Unmarshal([]byte(entries[0]), &got); err != nil || got.Seq != seq || got.By["LabelAnnotator"].Hash != "h" {
			t.Errorf("sidecar %d: %q %v", start, data, err)
		}
	}
}

// The hash is of the options with sorted keys: the order of the fields does not
// matter, a secret is not in it, and every annotator can be hashed.
func TestSidecarHashStable(t *testing.T) {
	type one struct {
		B      int
		A      string
		Nested struct{ Z, Y int }
		Key    string `secret:"true"`
	}
	type other struct {
		Key    string `secret:"true"`
		Nested struct{ Y, Z int }
		A      string
		B      int
	}
	x := one{B: 1, A: "x", Key: "SECRET ONE"}
	y := other{B: 1, A: "x", Key: "SECRET TWO"}
	sum := sha256.Sum256([]byte(`{"A":"x","B":1,"Nested":{"Y":0,"Z":0}}`))
	want := hex.EncodeToString(sum[:])
	if got := optionsHash(x); got != want {
		t.Errorf("hash %s, want %s", got, want)
	}
	if got := optionsHash(y); got != want {
		t.Errorf("another order of fields, another secret: %s", got)
	}
	x.A = "z"
	if optionsHash(x) == want {
		t.Error("a changed option kept the hash")
	}
	steps := annotators.AnnotateStep{}
	for _, m := range steps.Modules() {
		if optionsHash(m) == "" {
			t.Errorf("%s cannot be hashed", m.Name())
		}
	}
}

// Numbers go on from the newest segment of the folder.
func TestSeqContinuesAfterRestart(t *testing.T) {
	size := int64(len(madeUp(1)) + 1)
	dir := filepath.Join(t.TempDir(), "recording")
	defer useDiskFree(plenty)()
	first := NewLines()
	first.Configure(dir, 1)
	for i := 0; i < 5; i++ {
		if seq := first.Add("", "", []byte(madeUp(i))); seq != int64(i+1) {
			t.Fatalf("line %d is numbered %d", i, seq)
		}
	}
	first.Close()
	again := NewLines()
	again.Configure(dir, 1)
	defer again.Close()
	if seq := again.Add("", "", []byte(madeUp(5))); seq != 6 {
		t.Errorf("the first line after a restart is numbered %d, want 6", seq)
	}
	if got := again.Status(); got.Lines != 6 || got.Bytes < int(6*size) {
		t.Errorf("status %+v", got)
	}
	// A segment of an earlier process is not appended to.
	if raw, _ := names(t, dir); !slices.Equal(raw, []string{rawName(1), rawName(6)}) {
		t.Errorf("segments %v", raw)
	}
}

// Below 1 GiB free nothing is written, the status says why, and recording goes
// on when there is room again.
func TestRecorderPausesLowDisk(t *testing.T) {
	r, dir, clock := testRecorder(t, 10<<20, 1<<20)
	free := uint64(10 << 20)
	r.free = func(string) (uint64, error) { return free, nil }
	if r.record(1, *clock, []byte(madeUp(1))) {
		t.Fatal("a line was recorded with 10 MiB free")
	}
	if got := r.paused(); got != pausedLowDisk {
		t.Errorf("paused: %q", got)
	}
	if raw, _ := names(t, dir); len(raw) != 0 {
		t.Errorf("a segment was made: %v", raw)
	}
	free = 2 << 30
	// The disk is read again after a few seconds, not for every line.
	if r.record(2, *clock, []byte(madeUp(2))) {
		t.Error("the free space was read again at once")
	}
	*clock = clock.Add(freeCheckEvery)
	if !r.record(3, *clock, []byte(madeUp(3))) || r.paused() != "" {
		t.Errorf("not resumed: %q", r.paused())
	}
	// Through the Lines the status carries it.
	defer useDiskFree(func(string) (uint64, error) { return 1, nil })()
	l := NewLines()
	l.Configure(filepath.Join(t.TempDir(), "recording"), 1)
	defer l.Close()
	l.Add("", "", []byte(madeUp(1)))
	if s := l.Status(); !s.Enabled || s.Paused == nil || *s.Paused != pausedLowDisk || s.Lines != 0 {
		t.Errorf("status %+v", s)
	}
}

// What is recorded is private to the account: the folder and each file.
func TestRecordingFilesPrivate(t *testing.T) {
	size := int64(len(madeUp(1)) + 1)
	r, dir, _ := testRecorder(t, 100*size, 2*size+markerSize)
	for i := 1; i <= 5; i++ {
		r.record(int64(i), time.Now(), []byte(madeUp(i)))
	}
	r.annotate(1, Annotations{"M": {Hash: "h", Fields: map[string]any{}}})
	assertPrivate(t, dir, true)
	raw, ann := names(t, dir)
	if len(raw) != 3 || len(ann) != 3 {
		t.Fatalf("%v %v", raw, ann)
	}
	for _, name := range append(raw, ann...) {
		assertPrivate(t, filepath.Join(dir, name), false)
	}
}

// A folder that is a link is not recorded into.
func TestRecordingFolderSymlinkRefused(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "elsewhere")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "recording")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if _, _, err := openRecorder(link, 1<<20, 1<<18); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Errorf("opened a link: %v", err)
	}
}

// useDiskFree replaces the reading of the free space, and returns what puts it
// back, so that a test does not depend on the disk it runs on.
func useDiskFree(f func(string) (uint64, error)) (restore func()) {
	old := diskFree
	diskFree = f
	return func() { diskFree = old }
}

// rawLinesOf is the lines of a segment file.
func rawLinesOf(t *testing.T, dir, name string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// A segment holds numbers that follow one another: a line that was not recorded
// (a pause, a failed write, standard input) ends it, and the next line starts
// another, named by its own number.
func TestRecorderSegmentsAreContiguous(t *testing.T) {
	r, dir, clock := testRecorder(t, 10<<20, 1<<20)
	free := uint64(100 << 30)
	r.free = func(string) (uint64, error) { return free, nil }
	for _, seq := range []int64{1, 2} {
		if !r.record(seq, *clock, []byte(madeUp(int(seq)))) {
			t.Fatalf("line %d was not recorded", seq)
		}
	}
	// The disk fills with a segment open: lines 3 and 4 are skipped.
	free = 1 << 20
	*clock = clock.Add(freeCheckEvery)
	for _, seq := range []int64{3, 4} {
		if r.record(seq, *clock, []byte(madeUp(int(seq)))) {
			t.Fatalf("line %d was recorded on a full disk", seq)
		}
	}
	// Skipped lines leave no segment open: a pause is not a segment still waiting.
	if r.current() != nil || r.raw != nil || r.ann != nil {
		t.Error("a segment is open during the pause for low disk")
	}
	free = 100 << 30
	*clock = clock.Add(freeCheckEvery)
	r.record(5, *clock, []byte(madeUp(5)))
	// A line that did not come to the recorder (standard input): 6 is missing.
	r.record(7, *clock, []byte(madeUp(7)))
	r.record(8, *clock, []byte(madeUp(8)))
	raw, _ := names(t, dir)
	if want := []string{rawName(1), rawName(5), rawName(7)}; !slices.Equal(raw, want) {
		t.Fatalf("segments %v, want %v", raw, want)
	}
	for start, want := range map[int64][]string{1: {madeUp(1), madeUp(2)}, 5: {madeUp(5)}, 7: {madeUp(7), madeUp(8)}} {
		if got := rawLinesOf(t, dir, rawName(start)); !slices.Equal(got, want) {
			t.Errorf("segment %d: %q", start, got)
		}
	}
	// A line not recorded gets no entry, one that was does.
	by := Annotations{"M": {Hash: "h", Fields: map[string]any{}}}
	r.annotate(3, by)
	r.annotate(6, by)
	r.annotate(8, by)
	for start, entries := range map[int64]int{1: 0, 5: 0, 7: 1} {
		data, _ := os.ReadFile(filepath.Join(dir, annName(start)))
		if n := len(annotationLines(data)); n != entries {
			t.Errorf("sidecar %d has %d entries, want %d", start, n, entries)
		}
	}
}

// A failed write waiting to be retried ends the open segment too.
func TestRecorderRetryWaitClosesSegment(t *testing.T) {
	r, dir, clock := testRecorder(t, 10<<20, 1<<20)
	r.record(1, *clock, []byte(madeUp(1)))
	r.fail(os.ErrClosed)
	if r.record(2, *clock, []byte(madeUp(2))) {
		t.Fatal("recorded while waiting to retry")
	}
	if r.current() != nil || r.raw != nil || r.ann != nil {
		t.Error("a segment is open while waiting to retry")
	}
	*clock = clock.Add(retryEvery)
	if !r.record(3, *clock, []byte(madeUp(3))) {
		t.Fatal("not recorded after the wait")
	}
	if raw, _ := names(t, dir); !slices.Equal(raw, []string{rawName(1), rawName(3)}) {
		t.Errorf("segments %v", raw)
	}
}

// The numbers go on after lines that were never recorded, across a restart: the
// ones skipped while paused and the ones from standard input.
func TestSeqContinuesAfterUnrecordedLines(t *testing.T) {
	defer useDiskFree(plenty)()
	dir := filepath.Join(t.TempDir(), "recording")
	first := NewLines()
	first.Configure(dir, 1)
	first.Add("", "", []byte(madeUp(1)))
	first.Add("", "", []byte(madeUp(2)))
	first.AddUnrecorded("", "", []byte(madeUp(3)))
	first.AddUnrecorded("", "", []byte(madeUp(4)))
	first.Close()
	again := NewLines()
	again.Configure(dir, 1)
	defer again.Close()
	if seq := again.Add("", "", []byte(madeUp(5))); seq != 5 {
		t.Errorf("the first line after a restart is numbered %d, want 5", seq)
	}
	if raw, _ := names(t, dir); !slices.Equal(raw, []string{rawName(1), rawName(5)}) {
		t.Errorf("segments %v", raw)
	}
}

// A last pair of files with no line in it, left by a process that stopped before
// writing, is not a segment: the next line makes its own pair under that number,
// and nothing deletes what is being written.
func TestRestartWithEmptyLastPair(t *testing.T) {
	size := int64(len(madeUp(1)) + 1)
	dir := filepath.Join(t.TempDir(), "recording")
	first, _, err := openRecorder(dir, 100*size, 10*size)
	if err != nil {
		t.Fatal(err)
	}
	first.free = plenty
	first.record(1, time.Now(), []byte(madeUp(1)))
	first.record(2, time.Now(), []byte(madeUp(2)))
	first.close(0)
	for _, name := range []string{rawName(3), annName(3)} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, next, err := openRecorder(dir, 4*size, 10*size)
	if err != nil {
		t.Fatal(err)
	}
	r.free = plenty
	defer r.close(0)
	if next != 3 || len(r.segs) != 1 {
		t.Fatalf("next %d, %d segments", next, len(r.segs))
	}
	if raw, ann := names(t, dir); len(raw) != 1 || len(ann) != 1 {
		t.Errorf("the empty pair is still there: %v %v", raw, ann)
	}
	for seq := int64(3); seq <= 6; seq++ {
		if !r.record(seq, time.Now(), []byte(madeUp(int(seq)))) {
			t.Fatalf("line %d was not recorded", seq)
		}
	}
	starts := map[int64]int{}
	for _, s := range r.segs {
		starts[s.start]++
	}
	for start, n := range starts {
		if n != 1 {
			t.Errorf("%d segments start at %d", n, start)
		}
	}
	// The open segment is the one that holds the newest lines, on disk too.
	if got := rawLinesOf(t, dir, rawName(3)); !slices.Equal(got, []string{madeUp(3), madeUp(4), madeUp(5), madeUp(6)}) {
		t.Errorf("segment 3: %q", got)
	}
}

// A segment's name is never reused: a file that is there is not appended to.
func TestOpenSegmentRefusesExistingFile(t *testing.T) {
	r, dir, clock := testRecorder(t, 10<<20, 1<<20)
	if err := os.WriteFile(filepath.Join(dir, rawName(1)), []byte("OTHER\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r.record(1, *clock, []byte(madeUp(1))) {
		t.Error("recorded into a file that was there")
	}
	if got := rawLinesOf(t, dir, rawName(1)); !slices.Equal(got, []string{"OTHER"}) {
		t.Errorf("the file was changed: %q", got)
	}
}

// Pruning removes the recording's own files and nothing else: a folder or a
// link with a segment's name is left where it is.
func TestPruneLeavesWhatIsNotAFile(t *testing.T) {
	size := int64(len(madeUp(1)) + 1)
	r, dir, clock := testRecorder(t, 3*size, size)
	for i := 1; i <= 2; i++ {
		r.record(int64(i), *clock, []byte(madeUp(i)))
	}
	r.closeCurrent()
	// Segment 1 is replaced by a folder, and segment 2 by a link to a file elsewhere.
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	if err := os.WriteFile(outside, []byte("KEEP\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{rawName(1), rawName(2)} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, rawName(1)), 0o700); err != nil {
		t.Fatal(err)
	}
	linked := os.Symlink(outside, filepath.Join(dir, rawName(2))) == nil
	for i := 3; i <= 6; i++ {
		r.record(int64(i), *clock, []byte(madeUp(i)))
	}
	if info, err := os.Lstat(filepath.Join(dir, rawName(1))); err != nil || !info.IsDir() {
		t.Errorf("the folder was removed: %v", err)
	}
	if linked {
		if _, err := os.Lstat(filepath.Join(dir, rawName(2))); err != nil {
			t.Errorf("the link was removed: %v", err)
		}
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "KEEP\n" {
		t.Errorf("the file outside: %q %v", data, err)
	}
	if raw, _ := names(t, dir); len(raw) == 0 {
		t.Error("nothing recorded")
	}
}

// The mark of the numbers is private too.
func TestHighWaterPrivate(t *testing.T) {
	r, dir, _ := testRecorder(t, 10<<20, 1<<20)
	r.close(9)
	assertPrivate(t, filepath.Join(dir, highWaterName), false)
	if got := readHighWater(dir); got != 9 {
		t.Errorf("high-water %d", got)
	}
}

// A module that failed or was skipped added nothing, and no entry says it did. One
// that failed in part, such as the first of two services, has what it added.
func TestNoteAddedSkipsFailedModules(t *testing.T) {
	p := &pipeline{ids: []string{"s1"}, hashes: []map[string]string{{"Good": "h1", "Down": "h2", "Off": "h3", "Half": "h4"}}}
	rows := []core.TraceRow{
		{Module: "Good", Result: core.ResultAdded, Fields: [][2]string{{"x", "1"}}},
		{Module: "Down", Result: core.ResultFailed},
		{Module: "Off", Result: core.ResultSkipped, Skipped: true},
		{Module: "Half", Result: core.ResultFailed, Detail: "made up", Fields: [][2]string{{"y", "2"}}},
	}
	got := p.noteAdded(nil, 1, rows, core.APMessage{"x": "1", "y": 2.0})
	if len(got) != 2 || got["Good"].Hash != "h1" || got["Good"].Fields["x"] != "1" || got["Half"].Hash != "h4" || got["Half"].Fields["y"] != 2.0 {
		t.Errorf("entries %+v", got)
	}
}

// stamped is a made-up line the source stamped at ts, in seconds.
func stamped(n int, ts int64) string {
	return fmt.Sprintf(`{"timestamp":%d,"label":"H1","tail":"N%05d","text":"MADE UP %04d"}`, ts, n, n)
}

// A segment from an earlier run says it holds lines from the first line's time
// to the last complete line's, not the time its file was written; a part of a
// line at the end counts for nothing.
func TestSegmentTimesComeFromLines(t *testing.T) {
	r, dir, clock := testRecorder(t, 10<<20, 1<<20)
	for i, ts := range []int64{1760000000, 1760000100, 1760000200} {
		if !r.record(int64(i+1), *clock, []byte(stamped(i+1, ts))) {
			t.Fatalf("line %d was not recorded", i+1)
		}
	}
	r.close(3)
	path := filepath.Join(dir, rawName(1))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"timestamp":1769999999,"label":"H1","te`); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	fileTime := time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, fileTime, fileTime); err != nil {
		t.Fatal(err)
	}
	reopened, _, err := openRecorder(dir, 10<<20, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.close(0)
	_, _, from, to := reopened.totals()
	if want := time.Unix(1760000000, 0); !from.Equal(want) {
		t.Errorf("from %v, want %v", from, want)
	}
	if want := time.Unix(1760000200, 0); !to.Equal(want) {
		t.Errorf("to %v, want %v", to, want)
	}
}

// The status of a recording paused for low disk is not stale: it looks at the
// free space again, at most every few seconds, without waiting for a line.
func TestRecorderPausedLooksAtDiskAgain(t *testing.T) {
	r, _, clock := testRecorder(t, 10<<20, 1<<20)
	free := uint64(10 << 20)
	var reads int
	r.free = func(string) (uint64, error) { reads++; return free, nil }
	if r.record(1, *clock, []byte(madeUp(1))) || r.paused() != pausedLowDisk {
		t.Fatalf("not paused: %q", r.paused())
	}
	free = 2 << 30
	for range 5 {
		if got := r.paused(); got != pausedLowDisk {
			t.Fatalf("the free space was read again at once: %q", got)
		}
	}
	if reads != 1 {
		t.Errorf("%d reads of the disk before the wait is over", reads)
	}
	*clock = clock.Add(freeCheckEvery)
	if got := r.paused(); got != "" {
		t.Errorf("still paused with room on the disk: %q", got)
	}
	if !r.record(2, *clock, []byte(madeUp(2))) {
		t.Error("not recorded once the pause was cleared")
	}
}

// After a write that failed in part, the size pruning counts is the file's.
func TestRecorderPartialWriteSettlesSize(t *testing.T) {
	r, dir, clock := testRecorder(t, 10<<20, 1<<20)
	if !r.record(1, *clock, []byte(madeUp(1))) {
		t.Fatal("not recorded")
	}
	// A part of a line the count never saw, and then a write that fails.
	path := filepath.Join(dir, rawName(1))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("PARTIAL"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	_ = r.raw.Close()
	if r.record(2, *clock, []byte(madeUp(2))) {
		t.Fatal("a write to a closed file succeeded")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.segs) != 1 || r.segs[0].rawBytes != info.Size() {
		t.Errorf("the count is %d bytes, the file has %d", r.segs[0].rawBytes, info.Size())
	}
}

// After annotations that were written in part, the lines that follow still replay
// with the source and the tag they came with.
func TestRecorderPartialAnnotationKeepsTheNextMarker(t *testing.T) {
	r, dir, clock := testRecorder(t, 10<<20, 1<<20)
	if !r.recordFrom(1, *clock, []byte(madeUp(1)), "A", "east") {
		t.Fatal("not recorded")
	}
	// The disk is full in the middle of the write, and has room again after it.
	path, whole := filepath.Join(dir, annName(1)), r.ann
	if _, err := whole.WriteString(`{"seq":1,"by":{"LabelAnnotator":{"hash":"h","fi`); err != nil {
		t.Fatal(err)
	}
	full, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = full.Close(); _ = whole.Close() })
	r.ann = full
	r.annotate(1, Annotations{"LabelAnnotator": {Hash: "h"}})
	if r.ann == full {
		r.ann = whole
	}
	if !r.recordFrom(2, *clock, []byte(madeUp(2)), "B", "west") {
		t.Fatal("not recorded after the annotations")
	}
	var got []string
	if _, err := scanRecording(t.Context(), recordingSegments(dir), true, func(l RawLine) bool {
		got = append(got, fmt.Sprintf("%d %s %s", l.Seq, l.Source, l.Tag))
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"1 A east", "2 B west"}; !slices.Equal(got, want) {
		t.Errorf("replayed as %q, want %q", got, want)
	}
	if n, size, _, _ := r.totals(); n != 2 || size != folderBytes(t, dir) {
		t.Errorf("%d lines of %d bytes, want 2 of %d", n, size, folderBytes(t, dir))
	}
}

// What an annotator returned is what is recorded, whatever a later step does to
// the message it annotated.
func TestNoteAddedCopiesFields(t *testing.T) {
	p := &pipeline{ids: []string{"s1"}, hashes: []map[string]string{{"M": "h"}}}
	nested := map[string]any{"list": []any{"a", "b"}}
	flat := []string{"x", "y"}
	annotated := core.APMessage{"nested": nested, "flat": flat, "plain": "p"}
	rows := []core.TraceRow{{Module: "M", Result: core.ResultAdded, Fields: [][2]string{{"nested", ""}, {"flat", ""}, {"plain", ""}}}}
	got := p.noteAdded(nil, 1, rows, annotated)
	// A later step changes the message in place.
	nested["list"].([]any)[0] = "changed"
	nested["extra"] = true
	flat[0] = "changed"
	annotated["plain"] = "changed"
	fields := got["M"].Fields
	if v, _ := fields["nested"].(map[string]any); len(v) != 1 || v["list"].([]any)[0] != "a" {
		t.Errorf("nested %v", fields["nested"])
	}
	if v, _ := fields["flat"].([]string); v[0] != "x" {
		t.Errorf("flat %v", fields["flat"])
	}
	if fields["plain"] != "p" {
		t.Errorf("plain %v", fields["plain"])
	}
}

// segmentOf is the times of a folder that holds one raw file made of lines.
func segmentOf(t *testing.T, lines ...string) (from, to time.Time) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "recording")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, rawName(1))
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, fileTimeOfTest, fileTimeOfTest); err != nil {
		t.Fatal(err)
	}
	r, _, err := openRecorder(dir, 10<<20, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close(0)
	_, _, from, to = r.totals()
	return from, to
}

var fileTimeOfTest = time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC)

// A last line that does not decode, or says no time, or a segment with a time
// on one line only, still gives times, and never a zero or a span that runs backwards.
func TestSegmentTimesStepOverLinesWithoutATime(t *testing.T) {
	t1, t2 := time.Unix(1760000000, 0), time.Unix(1760000100, 0)
	noTime := `{"label":"H1","tail":"N00001","text":"MADE UP"}`
	cases := []struct {
		name     string
		lines    []string
		from, to time.Time
	}{
		{"last line is junk", []string{stamped(1, 1760000000), stamped(2, 1760000100), "junk"}, t1, t2},
		{"last line has no time", []string{stamped(1, 1760000000), stamped(2, 1760000100), noTime}, t1, t2},
		{"first line is junk", []string{"junk", stamped(1, 1760000000), stamped(2, 1760000100)}, t1, t2},
		{"no line has a time", []string{"junk", noTime, "more junk"}, fileTimeOfTest, fileTimeOfTest},
		{"only a middle line has a time", []string{"junk", stamped(1, 1760000000), noTime}, t1, t1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			from, to := segmentOf(t, c.lines...)
			if !from.Equal(c.from) || !to.Equal(c.to) {
				t.Errorf("from %v to %v, want %v to %v", from, to, c.from, c.to)
			}
		})
	}
}

// A segment with no time at all does not give a span that ends before it starts.
func TestTotalsNeverEndBeforeTheyStart(t *testing.T) {
	a := time.Unix(1760000000, 0)
	_, _, from, to := totalsOf([]*segment{{lines: 1, from: a, to: a.Add(time.Minute)}, {lines: 1, from: a.Add(time.Hour)}})
	if !from.Equal(a) || to.Before(from) {
		t.Errorf("from %v to %v", from, to)
	}
}

// Once the wait after a failed write is over the status no longer says the
// write failed, with no line to try it again.
func TestRecorderPausedAfterFailedWriteExpires(t *testing.T) {
	r, _, clock := testRecorder(t, 10<<20, 1<<20)
	r.fail(errors.New("made up"))
	if got := r.paused(); got != pausedFailed {
		t.Fatalf("paused %q", got)
	}
	*clock = clock.Add(retryEvery)
	got := r.paused()
	if got == "" || got == pausedFailed {
		t.Errorf("paused %q after the wait", got)
	}
}

// A value that refers to itself is cut short, not followed until the stack is gone.
func TestDeepCopyOfAMapThatHoldsItself(t *testing.T) {
	m := map[string]any{"a": 1}
	m["self"] = m
	got, ok := deepCopy(m).(map[string]any)
	if !ok || got["a"] != 1 {
		t.Fatalf("copy %v", got)
	}
	cur := got
	for range maxCopyDepth + 2 {
		next, ok := cur["self"].(map[string]any)
		if !ok {
			break
		}
		cur = next
	}
	if s, ok := cur["self"].(string); !ok || !strings.Contains(s, "too deeply") {
		t.Errorf("the end of the copy is %v", cur["self"])
	}
}

// What an earlier recording holds is not read through a link.
func TestKeepScannedRefusesALink(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "elsewhere")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, rawName(1)), []byte(stamped(1, 1760000000)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "recording")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	var l Lines
	l.Configure(link, 0)
	if got := l.Status(); got.Lines != 0 {
		t.Errorf("read %d lines through a link", got.Lines)
	}
}

// loopErrs is a value that holds itself in places typed as error.
type loopErrs []error

func (loopErrs) Error() string { return "loop" }

// Below the depth that is copied, a place typed as error cannot hold the text
// that stands for the value: it is left empty, and nothing panics. The two
// values put the depth limit on a place of either kind.
func TestDeepCopyStopsAtATypedPlace(t *testing.T) {
	e := make(loopErrs, 1)
	e[0] = e
	for name, v := range map[string]any{"itself": e, "one deeper": []any{e}} {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s: the copy panicked: %v", name, r)
				}
			}()
			deepCopy(v)
		}()
	}
}

// What one folder keeps is not shown for another: turning the recording off for
// a second folder says what that folder holds, also when a recording of the
// first was open until then.
func TestKeptTotalsAreOfTheirFolder(t *testing.T) {
	defer SetDiskFree(func(string) (uint64, error) { return 100 << 30, nil })()
	a, b := t.TempDir(), t.TempDir()
	two := stamped(1, 1760000000) + "\n" + stamped(2, 1760000001) + "\n"
	if err := os.WriteFile(filepath.Join(a, rawName(1)), []byte(two), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b, rawName(1)), []byte(stamped(1, 1760000000)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var l Lines
	defer l.Close()
	l.Configure(a, 0)
	if got := l.Status().Lines; got != 2 {
		t.Fatalf("the first folder keeps %d lines, want 2", got)
	}
	l.Configure(b, 0)
	if got := l.Status().Lines; got != 1 {
		t.Errorf("the second folder keeps %d lines, want 1", got)
	}
	l.Configure(a, 1)
	if st := l.Status(); !st.Enabled || st.Paused != nil {
		t.Fatalf("the recording did not open: %+v", st)
	}
	l.Configure(b, 0)
	if got := l.Status().Lines; got != 1 {
		t.Errorf("after a recording of the first folder closed, the second keeps %d lines, want 1", got)
	}
	l.Configure(b, 0)
	if got := l.Status().Lines; got != 1 {
		t.Errorf("asked again, the second folder keeps %d lines, want 1", got)
	}
}

// When the recording is deleted under the program, the lines go to a new one, in a
// private folder, and the status counts what is there. They used to go to a file
// that had no name any more, and were counted.
func TestRecorderStartsOverWhenItsFolderIsGone(t *testing.T) {
	for name, c := range map[string]struct {
		// A gap closes the segment, as a full one does.
		open bool
		take func(t *testing.T, dir string)
	}{
		"the folder, with a segment open":  {true, func(t *testing.T, dir string) { remove(t, dir) }},
		"the file that is written":         {true, func(t *testing.T, dir string) { remove(t, filepath.Join(dir, rawName(2))) }},
		"the folder, between two segments": {false, func(t *testing.T, dir string) { remove(t, dir) }},
		"the folder, and another is there": {false, func(t *testing.T, dir string) {
			if err := os.Rename(dir, dir+"-old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			if c.open && runtime.GOOS == "windows" {
				t.Skip("Windows does not delete a file that is open")
			}
			r, dir, clock := testRecorder(t, 10<<20, 1<<20)
			r.record(2, *clock, []byte(madeUp(2)))
			next := int64(3)
			if !c.open {
				r.closeCurrent()
				next = 5
			}
			c.take(t, dir)
			*clock = clock.Add(freeCheckEvery)
			for n := next; n < next+2; n++ {
				if !r.record(n, *clock, []byte(madeUp(int(n)))) {
					t.Fatalf("line %d was not recorded: %q", n, r.paused())
				}
			}
			if lines, _, _, _ := r.totals(); lines != 2 {
				t.Errorf("the status counts %d lines, want the 2 that are there", lines)
			}
			if got := rawLinesOf(t, dir, rawName(next)); !slices.Equal(got, []string{madeUp(int(next)), madeUp(int(next + 1))}) {
				t.Errorf("recorded %q", got)
			}
			assertPrivate(t, dir, true)
		})
	}
}

// A folder that cannot be made again pauses the recording, which goes on when it can.
func TestRecorderFolderCannotBeMadeAgain(t *testing.T) {
	r, dir, clock := testRecorder(t, 10<<20, 1<<20)
	r.record(1, *clock, []byte(madeUp(1)))
	r.closeCurrent()
	remove(t, dir)
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if r.record(2, *clock, []byte(madeUp(2))) || r.paused() != pausedFailed {
		t.Errorf("paused %q", r.paused())
	}
	if lines, _, _, _ := r.totals(); lines != 0 {
		t.Errorf("the status counts %d lines that are gone", lines)
	}
	remove(t, dir)
	*clock = clock.Add(retryEvery)
	if !r.record(3, *clock, []byte(madeUp(3))) || r.paused() != "" {
		t.Errorf("not recorded once the folder can be made: %q", r.paused())
	}
	assertPrivate(t, dir, true)
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}
