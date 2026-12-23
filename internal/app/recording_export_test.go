package app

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
func (h *Host) AddRawLine(line []byte) int64 { return h.rawLines.Add(line) }

// AddUnrecordedRawLine puts a line in the Host's ring as standard input does.
func (h *Host) AddUnrecordedRawLine(line []byte) int64 { return h.rawLines.AddUnrecorded(line) }
