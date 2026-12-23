package app

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The ring is bounded by bytes as well as lines: a few big lines push the oldest
// out, oldest first, and the newest is always kept.
func TestRingByteLimitEvictsOldestFirst(t *testing.T) {
	var r rawRing
	big := bytes.Repeat([]byte("x"), 1<<20)
	for range 40 {
		r.add(time.Now(), big, "", "")
	}
	got := r.Snapshot()
	if len(got) != 32 {
		t.Fatalf("%d lines held, want 32 of 1 MiB", len(got))
	}
	if got[0].Seq != 9 || got[len(got)-1].Seq != 40 {
		t.Errorf("lines %d to %d", got[0].Seq, got[len(got)-1].Seq)
	}
	// One line over the limit is still kept.
	var one rawRing
	one.add(time.Now(), bytes.Repeat([]byte("y"), ringMaxBytes+1), "", "")
	if n := len(one.Snapshot()); n != 1 {
		t.Errorf("%d lines held after one that is over the limit", n)
	}
}

// An annotation for a line that left the ring changes nothing and does not panic.
func TestRingAnnotateEvictedLine(t *testing.T) {
	var r rawRing
	for i := 1; i <= ringLines+5; i++ {
		r.add(time.Now(), []byte(madeUp(i)), "", "")
	}
	r.annotate(1, Annotations{"M": {Hash: "h"}})
	r.annotate(99999, Annotations{"M": {Hash: "h"}})
	r.annotate(ringLines+5, Annotations{"M": {Hash: "kept"}})
	got := r.Snapshot()
	if len(got) != ringLines || got[0].Seq != 6 {
		t.Fatalf("%d lines from %d", len(got), got[0].Seq)
	}
	for _, line := range got[:len(got)-1] {
		if line.Ann != nil {
			t.Fatalf("line %d was annotated", line.Seq)
		}
	}
	if got[len(got)-1].Ann["M"].Hash != "kept" {
		t.Error("the newest line has no annotation")
	}
}

// What Snapshot returns is the caller's: changing it does not change the ring.
func TestRingSnapshotIsACopy(t *testing.T) {
	var r rawRing
	seq := r.add(time.Now(), []byte(madeUp(1)), "", "")
	r.annotate(seq, Annotations{"M": {Hash: "h"}})
	got := r.Snapshot()
	got[0].Ann["N"] = Annotation{Hash: "other"}
	delete(got[0].Ann, "M")
	got[0] = RawLine{}
	again := r.Snapshot()
	if len(again) != 1 || again[0].Seq != seq || len(again[0].Ann) != 1 || again[0].Ann["M"].Hash != "h" {
		t.Errorf("the ring changed: %+v", again)
	}
	// The line is the ring's own copy: the caller's slice is not kept.
	src := []byte(madeUp(2))
	seq = r.add(time.Now(), src, "", "")
	src[0] = 'X'
	if line := r.Snapshot()[1]; line.Seq != seq || string(line.Line) != madeUp(2) {
		t.Errorf("the line follows the caller's slice: %q", line.Line)
	}
}

// With a recording on, 1,100 lines leave the last 1,000 in the ring and all
// 1,100 in the recording, and a line that left the ring before its annotations
// came still gets its entry.
func TestRecordingOutlastsRing(t *testing.T) {
	defer useDiskFree(plenty)()
	dir := filepath.Join(t.TempDir(), "recording")
	l := NewLines()
	l.Configure(dir, 50)
	defer l.Close()
	for i := 1; i <= 1100; i++ {
		l.Add("", "", []byte(madeUp(i)))
	}
	if ring := l.Ring(); len(ring) != 1000 || ring[0].Seq != 101 {
		t.Fatalf("%d lines in the ring", len(ring))
	}
	if s := l.Status(); s.Lines != 1100 {
		t.Fatalf("the recording holds %d lines", s.Lines)
	}
	l.Annotated(7, Annotations{"M": {Hash: "h", Fields: map[string]any{"x": "y"}}})
	var entries int
	files, _ := filepath.Glob(filepath.Join(dir, "ann-*.jsonl"))
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		entries += strings.Count(string(data), `"seq":7,`)
	}
	if entries != 1 {
		t.Errorf("%d entries for line 7", entries)
	}
}

// Numbers are given and written as one step: whatever the order the goroutines
// run in, line k of the file is the line numbered start+k.
func TestConcurrentAddKeepsSeqOrder(t *testing.T) {
	defer useDiskFree(plenty)()
	dir := filepath.Join(t.TempDir(), "recording")
	l := NewLines()
	l.Configure(dir, 50)
	const workers, each = 8, 100
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range each {
				l.Add("", "", []byte(fmt.Sprintf(`{"w":%d,"n":%d}`, w, n)))
			}
		}()
	}
	wg.Wait()
	// All 800 lines fit in one segment, so lines written out of the order of their
	// numbers would close it and start another at each gap.
	l.mu.RLock()
	for i := 1; i < len(l.rec.segs); i++ {
		if l.rec.segs[i].start <= l.rec.segs[i-1].start {
			t.Errorf("segment starts %d then %d", l.rec.segs[i-1].start, l.rec.segs[i].start)
		}
	}
	l.mu.RUnlock()
	l.Close()
	ring := l.Ring()
	if len(ring) != workers*each {
		t.Fatalf("%d lines in the ring", len(ring))
	}
	want := map[int64]string{}
	for _, line := range ring {
		want[line.Seq] = string(line.Line)
	}
	raw, _ := names(t, dir)
	if len(raw) != 1 {
		t.Fatalf("%d segments, want 1: the lines were written out of order: %v", len(raw), raw)
	}
	var total int
	for _, name := range raw {
		var start int64
		if _, err := fmt.Sscanf(name, "raw-%d.jsonl", &start); err != nil {
			t.Fatal(err)
		}
		for k, line := range rawLinesOf(t, dir, name) {
			if want[start+int64(k)] != line {
				t.Fatalf("%s line %d is %q, but line %d is %q", name, k, line, start+int64(k), want[start+int64(k)])
			}
			total++
		}
	}
	if total != workers*each {
		t.Errorf("%d lines recorded", total)
	}
}
