package app_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
)

// chunks gives its data in reads of at most size bytes, as a connection does.
type chunks struct {
	data []byte
	size int
}

func (c *chunks) Read(p []byte) (int, error) {
	if len(c.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p[:min(len(p), c.size)], c.data)
	c.data = c.data[n:]
	return n, nil
}

// The line reader does what it says for any bytes in any size of read: the lines
// between the newlines, without the space around them, and each that is too long is
// skipped and counted. Each line is decoded too.
//
// go test -run '^$' -fuzz FuzzReadLines -fuzztime 1m ./internal/app
func FuzzReadLines(f *testing.F) {
	for _, s := range []string{"", "\n", "a\nb", "a\r\n\r\n b \n", "\r\r\r", `{"tail":"N00001","text":"x"}` + "\n", `{"vdl2":{}}` + "\n[]\n1\n", "\x00\n\xff\n"} {
		f.Add([]byte(s), 1, 0)
		f.Add([]byte(s), 4096, 0)
	}
	// Around the longest line, with each kind of end.
	for _, s := range []string{"", "x", "\n", "\r\ny", "\r\r\ny", " \n", "x\n", "\r"} {
		f.Add([]byte(s), 5000, app.MaxLineBytes)
	}
	f.Add([]byte("z\ny\n"), 1<<20, 4096) // the size of the reader's buffer
	f.Fuzz(func(t *testing.T, data []byte, size, pad int) {
		if size < 1 || pad < 0 || pad > app.MaxLineBytes+8 {
			return
		}
		text := append(bytes.Repeat([]byte("p"), pad), data...)
		var want, got [][]byte
		skipped := 0
		for line := range bytes.Lines(text) {
			switch trimmed := bytes.TrimSpace(line); {
			// A line may have its two bytes of an end beyond the longest.
			case len(line) > app.MaxLineBytes+2, len(trimmed) > app.MaxLineBytes:
				skipped++
			case len(trimmed) > 0:
				want = append(want, trimmed)
			}
		}
		before := app.BadLines.Load()
		if err := app.ReadLines("fuzz", &chunks{text, size}, func(line []byte) { got = append(got, line) }); err != nil {
			t.Fatal(err)
		}
		if n := int(app.BadLines.Load() - before); n != skipped {
			t.Errorf("%d lines were skipped, want %d", n, skipped)
		}
		if len(got) != len(want) {
			t.Fatalf("%d lines, want %d", len(got), len(want))
		}
		for i := range got {
			if !bytes.Equal(got[i], want[i]) {
				t.Fatalf("line %d: %.60q, want %.60q", i, got[i], want[i])
			}
			if m, err := app.DecodeLine(got[i]); err == nil {
				m.Summary()
			}
		}
	})
}
