package app

import (
	"encoding/json"
	"time"
)

// WithLines is withLines, for tests in app_test.
func (p *pipeline) WithLines(lines *Lines) { p.withLines(lines) }

// SetSegmentBytes sets the size of a segment, and returns what puts it back.
func SetSegmentBytes(n int64) (restore func()) {
	old := segmentBytes
	segmentBytes = n
	return func() { segmentBytes = old }
}

// SetDiskFree replaces the reading of the free space, and returns what puts
// it back.
func SetDiskFree(f func(dir string) (uint64, error)) (restore func()) {
	old := diskFree
	diskFree = f
	return func() { diskFree = old }
}

// RawLines is the Host's ring, for tests in app_test.
func (h *Host) RawLines() []RawLine { return h.rawLines.Ring() }

// AddRawLine puts a line in the Host's ring as a source would, and returns its
// number.
func (h *Host) AddRawLine(line []byte) int64 { return h.rawLines.Add("", "", line) }

// AddRawLineFrom puts a line in the Host's ring as the source called source, with
// tag, would.
func (h *Host) AddRawLineFrom(source, tag string, line []byte) int64 {
	return h.rawLines.Add(source, tag, line)
}

// AddUnrecordedRawLine puts a line in the Host's ring as standard input does.
func (h *Host) AddUnrecordedRawLine(line []byte) int64 {
	return h.rawLines.AddUnrecorded(stdinSource, "", line)
}

// RecordingOpen reports whether the recording has a segment open.
func (h *Host) RecordingOpen() bool {
	h.rawLines.mu.RLock()
	defer h.rawLines.mu.RUnlock()
	if h.rawLines.rec == nil {
		return false
	}
	h.rawLines.rec.mu.Lock()
	defer h.rawLines.rec.mu.Unlock()
	return h.rawLines.rec.raw != nil
}

// BreakRecording closes the open segment's file under the recorder, so that the
// next write fails as a write to a disk that went away would.
func (h *Host) BreakRecording() {
	h.rawLines.mu.RLock()
	defer h.rawLines.mu.RUnlock()
	h.rawLines.rec.mu.Lock()
	defer h.rawLines.rec.mu.Unlock()
	_ = h.rawLines.rec.raw.Close()
}

// RecordingClockAhead moves the recorder's clock d ahead of the real one.
func (h *Host) RecordingClockAhead(d time.Duration) {
	h.rawLines.mu.RLock()
	defer h.rawLines.mu.RUnlock()
	h.rawLines.rec.mu.Lock()
	defer h.rawLines.rec.mu.Unlock()
	h.rawLines.rec.now = func() time.Time { return time.Now().Add(d) }
}

// HearStatus opens a stream on the Host's hub, as a page does, and returns what
// gives the status events published since the last call, oldest first, and
// what closes the stream.
func (h *Host) HearStatus() (heard func() []Status, stop func()) {
	c, ok := h.hub.add()
	if !ok {
		panic("no room for another stream")
	}
	return func() []Status {
		var out []Status
		for {
			select {
			case ev := <-c.c:
				if ev.name != EventStatus {
					continue
				}
				var s Status
				if err := json.Unmarshal(ev.data, &s); err != nil {
					panic(err)
				}
				out = append(out, s)
			default:
				return out
			}
		}
	}, func() { h.hub.remove(c) }
}

// record does what Lines does with a line, for one of no particular source, which
// most of the recorder's tests are.
func (r *recorder) record(seq int64, at time.Time, line []byte) bool {
	r.startOver()
	return r.recordFrom(seq, at, line, "", "")
}
