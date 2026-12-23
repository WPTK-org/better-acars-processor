package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
)

// plenty is the free space of a disk with room to spare.
func plenty(string) (uint64, error) { return 100 << 30, nil }

// madeUp is a made-up ACARS line. Its length does not depend on n below 10000.
func madeUp(n int) string {
	return fmt.Sprintf(`{"timestamp":1760000000,"label":"H1","tail":"N%05d","flight":"XX%04d","text":"MADE UP %04d"}`, n, n, n)
}

// testRecorder opens a recorder in a folder of its own, with plenty of disk and a
// clock the test moves.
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
	t.Cleanup(r.close)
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
		default:
			t.Errorf("an unexpected file in the recording folder: %s", e.Name())
		}
	}
	return raw, ann
}

func folderBytes(t *testing.T, dir string) (total int64) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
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
	seg := 3 * size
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

// A line whose annotations arrive after its segment was closed still gets its
// entry, in its own segment's sidecar.
func TestRecorderSidecarOfClosedSegment(t *testing.T) {
	size := int64(len(madeUp(1)) + 1)
	r, dir, _ := testRecorder(t, 100*size, 2*size)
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
		if err := json.Unmarshal(data, &got); err != nil || got.Seq != seq || got.By["LabelAnnotator"].Hash != "h" {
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
	first := NewLines()
	first.Configure(dir, 1)
	for i := 0; i < 5; i++ {
		if seq := first.Add("test", []byte(madeUp(i))); seq != int64(i+1) {
			t.Fatalf("line %d is numbered %d", i, seq)
		}
	}
	first.Close()
	again := NewLines()
	again.Configure(dir, 1)
	defer again.Close()
	if seq := again.Add("test", []byte(madeUp(5))); seq != 6 {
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
	l := NewLines()
	l.Configure(filepath.Join(t.TempDir(), "recording"), 1)
	defer l.Close()
	l.rec.free = func(string) (uint64, error) { return 1, nil }
	l.Add("test", []byte(madeUp(1)))
	if s := l.Status(); !s.Enabled || s.Paused == nil || *s.Paused != pausedLowDisk || s.Lines != 0 {
		t.Errorf("status %+v", s)
	}
}

// What is recorded is private to the account: the folder and each file.
func TestRecordingFilesPrivate(t *testing.T) {
	size := int64(len(madeUp(1)) + 1)
	r, dir, _ := testRecorder(t, 100*size, 2*size)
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
