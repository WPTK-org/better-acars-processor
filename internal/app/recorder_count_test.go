package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// threeSegments records six lines in three segments, closes the recording, and
// returns its folder and what the status then says of it.
func threeSegments(t *testing.T) (dir string, before keptFiles) {
	t.Helper()
	size := int64(len(madeUp(1)) + 1)
	r, dir, clock := testRecorder(t, 100*size, 2*size+markerSize)
	for i := range 6 {
		*clock = clock.Add(time.Minute)
		if !r.record(int64(i+1), *clock, []byte(madeUp(i+1))) {
			t.Fatalf("line %d was not recorded", i+1)
		}
	}
	before.lines, before.size, before.from, before.to = r.totals()
	r.close(6)
	if raw, _ := names(t, dir); len(raw) != 3 || before.lines != 6 {
		t.Fatalf("%d lines in %v", before.lines, raw)
	}
	return dir, before
}

// swap replaces the lines of a segment without a trace: the size and the time stay.
// Only one that is read again shows it.
func swap(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte(strings.Repeat("x", int(info.Size())-1) + "\n")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
}

// A start takes the lines of the closed segments from their counts, and reads the
// newest, from which the numbers go on.
func TestRecorderStartReadsTheNewestSegmentOnly(t *testing.T) {
	dir, before := threeSegments(t)
	swap(t, filepath.Join(dir, rawName(1)))
	swap(t, filepath.Join(dir, rawName(3)))
	r, next, err := openRecorder(dir, 1<<20, 1<<18)
	if err != nil {
		t.Fatal(err)
	}
	lines, size, from, _ := r.totals()
	if lines != 6 || next != 7 || size != before.size || !from.Equal(before.from) {
		t.Errorf("%d lines and %d bytes from %v, next %d; before the start %+v", lines, size, from, next, before)
	}
	// The count of the newest is there too, and does not decide the numbers.
	swap(t, filepath.Join(dir, rawName(5)))
	if segs, err := readSegments(dir, true); err != nil || segs[len(segs)-1].lines != 1 {
		t.Errorf("the newest segment was not read: %+v %v", segs, err)
	}
}

// A count that is missing, cut short, of another file or not a count is not used. The
// segment is read and its count written again, with the recording on or off.
func TestRecorderCountsAgainWhatItCannotTrust(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, raw, count string){
		"missing": func(t *testing.T, _, count string) { remove(t, count) },
		"cut short": func(t *testing.T, _, count string) {
			data, _ := os.ReadFile(count)
			write(t, count, string(data[:len(data)/2]))
		},
		"empty":         func(t *testing.T, _, count string) { write(t, count, "") },
		"not a number":  func(t *testing.T, _, count string) { write(t, count, `{"lines":"many"}`) },
		"none in it":    func(t *testing.T, _, count string) { write(t, count, `{}`) },
		"of a new time": func(t *testing.T, raw, _ string) { at := time.Now().Add(time.Hour); _ = os.Chtimes(raw, at, at) },
		"of a new size": func(t *testing.T, raw, _ string) {
			info, _ := os.Stat(raw)
			data, _ := os.ReadFile(raw)
			write(t, raw, string(data)+madeUp(9)+"\n")
			_ = os.Chtimes(raw, info.ModTime(), info.ModTime())
		},
	} {
		for _, clean := range []bool{true, false} {
			dir, _ := threeSegments(t)
			raw, count := filepath.Join(dir, rawName(1)), filepath.Join(dir, countName(1))
			spoil(t, raw, count)
			want, err := countLines(raw)
			if err != nil {
				t.Fatal(err)
			}
			segs, err := readSegments(dir, clean)
			if err != nil || len(segs) != 3 || segs[0].lines != want {
				t.Errorf("%s: %+v %v, want %d lines in the first", name, segs, err, want)
				continue
			}
			info, _ := os.Lstat(raw)
			if s := readCount(dir, 1, info); s == nil || s.lines != want {
				t.Errorf("%s: the count written again is %+v", name, s)
			}
			assertPrivate(t, count, false)
		}
	}
}

// A count goes with its segment, and one without a segment goes at a start.
func TestRecorderCountsGoWithTheirSegments(t *testing.T) {
	dir, _ := threeSegments(t)
	write(t, filepath.Join(dir, countName(2)), "{}")
	size := int64(len(madeUp(1)) + 1)
	r, _, err := openRecorder(dir, 5*size, 2*size+markerSize)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close(0)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		if countNameRE.MatchString(e.Name()) {
			got = append(got, e.Name())
		}
	}
	if raw, _ := names(t, dir); !slices.Equal(raw, []string{rawName(3), rawName(5)}) || !slices.Equal(got, []string{countName(3), countName(5)}) {
		t.Errorf("segments %v, counts %v", raw, got)
	}
}

// After a crash there is no count for the segment that was open. No number is given
// twice, and no line is counted twice or lost.
func TestRecorderNumbersAfterACrash(t *testing.T) {
	size := int64(len(madeUp(1)) + 1)
	r, dir, clock := testRecorder(t, 100*size, 2*size+markerSize)
	for i := range 5 {
		r.record(int64(i+1), *clock, []byte(madeUp(i+1)))
	}
	// The crash: the files are as they are, and nothing is closed.
	for restart := range 3 {
		next, seq, err := openRecorder(dir, 100*size, 2*size+markerSize)
		if err != nil {
			t.Fatal(err)
		}
		next.free = plenty
		if lines, _, _, _ := next.totals(); lines != 5+restart || seq != int64(6+restart) {
			t.Errorf("start %d: %d lines and the next is %d, want %d and %d", restart+1, lines, seq, 5+restart, 6+restart)
		}
		if !next.record(seq, *clock, []byte(madeUp(int(seq)))) {
			t.Fatalf("line %d was not recorded", seq)
		}
		t.Cleanup(func() { next.close(0) })
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
