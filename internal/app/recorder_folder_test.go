package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// feed is a recording as a run writes it, through Lines, which gives the numbers.
type feed struct {
	*Lines
	t     *testing.T
	dir   string
	clock time.Time
}

func newFeed(t *testing.T, dir string) *feed {
	t.Helper()
	f := &feed{Lines: NewLines(), t: t, dir: dir, clock: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	f.Configure(dir, 1)
	if f.rec == nil {
		t.Fatal("the recording did not open")
	}
	f.rec.free, f.rec.now = plenty, func() time.Time { return f.clock }
	f.rec.segBytes = 10 * int64(len(madeUp(1))+1)
	t.Cleanup(f.Close)
	return f
}

// lines takes n lines in and returns the number of the last.
func (f *feed) lines(n int) (seq int64) {
	for range n {
		seq = f.Add("test", "", []byte(madeUp(int(f.ring.lastSeq())+1)))
	}
	return seq
}

// check fails unless the folder holds want lines, each with a number of its own, the
// status says so, and the last is numbered last.
func (f *feed) check(want int, last int64) {
	f.t.Helper()
	f.rec.mu.Lock()
	f.rec.closeCurrent()
	f.rec.mu.Unlock()
	read, newest := 0, int64(0)
	left, err := scanRecording(context.Background(), recordingSegments(f.dir), false, func(raw RawLine) bool {
		read++
		if raw.Seq <= newest {
			f.t.Errorf("line %d after line %d", raw.Seq, newest)
		}
		newest = raw.Seq
		return true
	})
	if err != nil || read != want || left != 0 || newest != last {
		f.t.Errorf("%d lines up to number %d, %d left out, %v; want %d up to %d", read, newest, left, err, want, last)
	}
	if s := f.Status(); s.Lines != want || s.Paused != nil {
		f.t.Errorf("the status says %+v, want %d lines", s, want)
	}
}

func rename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

// The drive goes away while a recording is on, and comes back. Nothing is recorded in
// between, and then the old lines are counted, towards the limit too, and the numbers
// go on.
func TestRecordingWhenTheDriveComesBack(t *testing.T) {
	home := filepath.Join(t.TempDir(), "drive")
	dir := filepath.Join(home, "recording")
	f := newFeed(t, dir)
	f.lines(50)
	f.check(50, 50)
	rename(t, home, home+"-away")
	// Nothing can be made where the drive was.
	write(t, home, "")
	for range 3 {
		f.lines(2)
		if s := f.Status(); s.Paused == nil || *s.Paused != pausedFailed || s.Lines != 0 {
			t.Fatalf("the status without the folder: %+v", s)
		}
		f.clock = f.clock.Add(retryEvery)
	}
	remove(t, home)
	rename(t, home+"-away", home)
	last := f.lines(5)
	f.check(55, last)
	f.rec.capBytes = 30 * int64(len(madeUp(1))+1)
	f.lines(10)
	f.rec.closeCurrent()
	if held := folderBytes(t, dir); held > f.rec.capBytes+f.rec.segBytes {
		t.Errorf("%d bytes with a cap of %d: the old segments do not count", held, f.rec.capBytes)
	}
}

// An older recording is put into the folder of a program that runs. Its lines and the
// new ones keep numbers of their own, and nothing is left out by a replay.
func TestRecordingWhenAnOlderOneIsPutBack(t *testing.T) {
	for name, c := range map[string]struct {
		// Lines taken in before, and whether the last segment is still open then.
		before int
		open   bool
		// Lines of the program that are still in the folder afterwards.
		stay int
		put  func(t *testing.T, dir, old string)
	}{
		"before the first line":        {0, false, 0, swapFolders},
		"after some":                   {10, false, 0, swapFolders},
		"while a file is open":         {13, true, 0, swapFolders},
		"after more lines than it has": {80, false, 0, swapFolders},
		"beside what is there": {5, true, 5, func(t *testing.T, dir, old string) {
			for _, s := range recordingSegments(old) {
				if s.start == 1 {
					continue // The program has a file with this name.
				}
				rename(t, s.raw, filepath.Join(dir, rawName(s.start)))
				rename(t, s.ann, filepath.Join(dir, annName(s.start)))
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			if c.open && c.stay == 0 && runtime.GOOS == "windows" {
				t.Skip("Windows does not move a folder with an open file")
			}
			dir, old := filepath.Join(t.TempDir(), "recording"), filepath.Join(t.TempDir(), "recording")
			earlier := newFeed(t, old)
			earlier.lines(60)
			earlier.check(60, 60)
			earlier.Close()
			there := 60
			if c.stay > 0 {
				there -= int(recordingSegments(old)[0].span)
			}

			f := newFeed(t, dir)
			f.lines(c.before)
			if !c.open {
				f.rec.closeCurrent()
			}
			c.put(t, dir, old)
			before := sidecars(t, dir)
			// The annotators were still at work on a line of before.
			f.clock = f.clock.Add(freeCheckEvery)
			last := f.lines(5)
			f.Annotated(1, Annotations{"M": {Hash: "made up", Fields: map[string]any{"x": 1}}})
			if last != int64(max(60, c.before)+5) {
				t.Errorf("the last line has number %d", last)
			}
			f.check(there+c.stay+5, last)
			for path, data := range before {
				if after, err := os.ReadFile(path); err != nil || string(after) != data {
					t.Errorf("%s was changed: %v", filepath.Base(path), err)
				}
			}
		})
	}
}

func swapFolders(t *testing.T, dir, old string) {
	rename(t, dir, dir+"-new")
	rename(t, old, dir)
}

// sidecars are the files with annotations in dir, by path.
func sidecars(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, s := range recordingSegments(dir) {
		data, err := os.ReadFile(s.ann)
		if err != nil {
			t.Fatal(err)
		}
		out[s.ann] = string(data)
	}
	return out
}

// A stop while the folder is away, or is another one, writes nothing into it.
func TestRecordingStoppedWithoutItsFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "recording")
	f := newFeed(t, dir)
	f.lines(3)
	f.rec.closeCurrent()
	remove(t, dir)
	f.Close()
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("the folder was made again: %v", err)
	}
}
