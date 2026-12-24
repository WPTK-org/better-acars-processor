package app

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
)

// warnings counts what is logged for the rest of the test.
type warnings struct{ n int }

func (*warnings) Levels() []log.Level     { return []log.Level{log.WarnLevel, log.ErrorLevel} }
func (w *warnings) Fire(*log.Entry) error { w.n++; return nil }

func countWarnings(t *testing.T) *warnings {
	t.Helper()
	w := &warnings{}
	old := log.StandardLogger().ReplaceHooks(log.LevelHooks{})
	log.AddHook(w)
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(old) })
	return w
}

// One old segment that cannot be deleted does not lift the cap: the next one goes. It
// is logged once, and the segment goes when it can.
func TestRecorderGoesPastASegmentThatStays(t *testing.T) {
	size := int64(len(madeUp(1)) + 1)
	seg := 3*size + markerSize
	r, dir, clock := testRecorder(t, 3*seg, seg)
	stays, tries := rawName(1), 0
	r.remove = func(path string) error {
		if filepath.Base(path) == stays {
			tries++
			return errors.New("made up: in use")
		}
		return removeRegular(path)
	}
	logged := countWarnings(t)
	for i := range 300 {
		if !r.record(int64(i+1), *clock, []byte(madeUp(i+1))) {
			t.Fatalf("line %d was not recorded: %q", i+1, r.paused())
		}
		if _, held, _, _ := r.totals(); held > r.capBytes {
			t.Fatalf("%d bytes after line %d, the cap is %d", held, i+1, r.capBytes)
		}
	}
	if raw, _ := names(t, dir); len(raw) < 3 || raw[0] != rawName(1) || raw[1] < rawName(290) {
		t.Errorf("segments %v, want the first and the newest", raw)
	}
	if logged.n != 1 || tries != 1 {
		t.Errorf("%d warnings and %d tries in one moment, want 1 of each", logged.n, tries)
	}
	*clock = clock.Add(retryEvery)
	r.record(301, *clock, []byte(madeUp(301)))
	if logged.n != 1 || tries != 2 {
		t.Errorf("%d warnings and %d tries after a while, want 1 and 2", logged.n, tries)
	}
	stays = ""
	*clock = clock.Add(retryEvery)
	r.record(302, *clock, []byte(madeUp(302)))
	r.record(303, *clock, []byte(madeUp(303)))
	r.record(304, *clock, []byte(madeUp(304)))
	if raw, _ := names(t, dir); slices.Contains(raw, rawName(1)) {
		t.Errorf("the segment is still there once it can be deleted: %v", raw)
	}
}

// When nothing can be deleted the recording pauses, a segment above its cap, and says
// why. It goes on when something can.
func TestRecorderPausesWhenNothingCanBeDeleted(t *testing.T) {
	size := int64(len(madeUp(1)) + 1)
	seg := 3*size + markerSize
	r, dir, clock := testRecorder(t, 2*seg, seg)
	r.remove = func(string) error { return errors.New("made up: no permission") }
	logged := countWarnings(t)
	recorded := 0
	for i := range 100 {
		if r.record(int64(i+1), *clock, []byte(madeUp(i+1))) {
			recorded++
		}
	}
	lines, held, _, _ := r.totals()
	if held != folderBytes(t, dir) || held > r.capBytes+2*seg || r.paused() != pausedFull {
		t.Errorf("%d bytes counted, %d there, with a cap of %d, paused %q", held, folderBytes(t, dir), r.capBytes, r.paused())
	}
	if logged.n != 1 || lines != recorded {
		t.Errorf("%d warnings, %d lines counted and %d recorded", logged.n, lines, recorded)
	}
	r.remove = removeRegular
	*clock = clock.Add(retryEvery)
	if !r.record(101, *clock, []byte(madeUp(101))) || r.paused() != "" {
		t.Errorf("still paused: %q", r.paused())
	}
	r.closeCurrent()
	if held := folderBytes(t, dir); held > r.capBytes {
		t.Errorf("%d bytes with a cap of %d", held, r.capBytes)
	}
}

// Of a segment whose sidecar alone could not be deleted, only that still counts.
func TestRecorderCountsWhatIsLeftOfASegment(t *testing.T) {
	size := int64(len(madeUp(1)) + 1)
	seg := 2*size + markerSize
	r, dir, clock := testRecorder(t, 2*seg, seg)
	r.remove = func(path string) error {
		if strings.HasPrefix(filepath.Base(path), "ann-") {
			return errors.New("made up: in use")
		}
		return removeRegular(path)
	}
	for i := range 5 {
		r.record(int64(i+1), *clock, []byte(madeUp(i+1)))
	}
	r.closeCurrent() // Windows gives the size of an open file late.
	lines, held, _, _ := r.totals()
	if raw, _ := names(t, dir); lines != 3 || held != folderBytes(t, dir) || !slices.Equal(raw, []string{rawName(3), rawName(5)}) {
		t.Errorf("%d lines and %d bytes, the folder holds %d bytes: %v", lines, held, folderBytes(t, dir), raw)
	}
}

// The real thing: a file that is open on Windows, and on others a folder that nothing
// may be deleted from.
func TestRecorderWithAFolderThatCannotBeDeletedFrom(t *testing.T) {
	size := int64(len(madeUp(1)) + 1)
	r, dir, clock := testRecorder(t, 4*size, 100000*size)
	r.record(1, *clock, []byte(madeUp(1)))
	r.record(3, *clock, []byte(madeUp(3))) // the gap closes segment 1
	free := func() {}
	if runtime.GOOS == "windows" {
		f, err := os.Open(filepath.Join(dir, rawName(1)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		free = func() { _ = f.Close() }
	} else {
		if os.Getuid() == 0 {
			t.Skip("root deletes anything")
		}
		allow := func() { _ = os.Chmod(dir, 0o700) } //nolint:gosec // the folder's own mode
		if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // a folder that cannot be written
			t.Fatal(err)
		}
		t.Cleanup(allow)
		free = allow
	}
	logged := countWarnings(t)
	for i := range 1000 {
		if !r.record(int64(i+4), *clock, []byte(madeUp(i+4))) {
			t.Fatalf("line %d was not recorded: %q", i+4, r.paused())
		}
	}
	if logged.n != 1 {
		t.Errorf("%d warnings for 1,000 lines, want 1", logged.n)
	}
	free()
	*clock = clock.Add(retryEvery)
	if !r.record(2000, *clock, []byte(madeUp(2000))) || r.paused() != "" {
		t.Errorf("not recording again: %q", r.paused())
	}
	if raw, _ := names(t, dir); slices.Contains(raw, rawName(1)) {
		t.Errorf("the old segment is still there: %v", raw)
	}
}
