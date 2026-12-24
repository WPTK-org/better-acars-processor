package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The recording is read from files that another program can change. Whatever they
// hold, a line is numbered within its segment, after the one before it, and is one
// that a replay can take in.
//
// go test -run '^$' -fuzz FuzzRecording -fuzztime 1m ./internal/app
func FuzzRecording(f *testing.F) {
	line := `{"timestamp":1600000000,"label":"H1","tail":"N00001","text":"MADE UP"}` + "\n"
	for _, c := range [][3]string{
		{line + line, `{"seq":1,"src":"MADE UP","tag":"A"}` + "\n" + `{"seq":2,"by":{"A":{"hash":"b","fields":{"c":1}}}}` + "\n", line},
		{line + line + line, "", line},
		{"\n\r\n  \n" + line, `{"seq":9,"by":{"A":{}}}` + "\n", ""},
		{line + "half a line", "half a line", "\x00\xff\n"},
		{"", `{"seq":-1,"src":""}` + "\n" + `{"seq":1e40}` + "\n" + "[]\n", "\n"},
	} {
		f.Add([]byte(c[0]), []byte(c[1]), []byte(c[2]))
	}
	dir := f.TempDir()
	const second = 3
	f.Fuzz(func(t *testing.T, raw, ann, next []byte) {
		for name, data := range map[string][]byte{rawName(1): raw, annName(1): ann, rawName(second): next, annName(second): ann} {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		read := func() (lines []RawLine, left int) {
			left, err := scanRecording(context.Background(), recordingSegments(dir), true, func(l RawLine) bool {
				l.Line = bytes.Clone(l.Line)
				lines = append(lines, l)
				return true
			})
			if err != nil {
				t.Fatal(err)
			}
			return lines, left
		}
		lines, left := read()
		if most := bytes.Count(raw, []byte("\n")) + bytes.Count(next, []byte("\n")); len(lines)+left > most {
			t.Errorf("%d lines and %d left out, of %d", len(lines), left, most)
		}
		var last int64
		for _, l := range lines {
			if l.Seq <= last {
				t.Errorf("line %d comes after %d", l.Seq, last)
			}
			last = l.Seq
			if len(l.Line) > MaxLineBytes+1 || len(bytes.TrimSpace(l.Line)) == 0 && len(l.Line) <= MaxLineBytes || bytes.ContainsRune(l.Line, '\n') {
				t.Errorf("line %d has %d bytes: %.60q", l.Seq, len(l.Line), l.Line)
			}
		}
		if again, leftAgain := read(); leftAgain != left || !reflect.DeepEqual(again, lines) {
			t.Error("the same files are read in another way the second time")
		}
	})
}
