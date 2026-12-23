package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The made-up recording of testdata/gui is what the recorder writes: the same lines, put through the recorder,
// give the same two files byte for byte, so a change to the shape of a recording shows up here and not in the
// browser check of the Replay page. The recorder writes a marker with the source and tag of the first line.
func TestGUIRecordingIsWhatTheRecorderWrites(t *testing.T) {
	fixture := filepath.Join("..", "..", "testdata", "gui", "recording")
	read := func(dir, name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // a fixture of this repository, or a folder of this test
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	raw := read(fixture, "raw-000000000001.jsonl")
	ann := read(fixture, "ann-000000000001.jsonl")

	r, dir, clock := testRecorder(t, 100<<20, 8<<20)
	for i, line := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
		if !r.recordFrom(int64(i+1), *clock, []byte(line), "ACARS", "") {
			t.Fatalf("line %d was not recorded", i+1)
		}
	}
	for _, line := range strings.Split(strings.TrimSuffix(ann, "\n"), "\n") {
		if strings.Contains(line, `"src"`) {
			continue // a marker: recordFrom wrote it with the line
		}
		var a struct {
			Seq int64       `json:"seq"`
			By  Annotations `json:"by"`
		}
		if err := json.Unmarshal([]byte(line), &a); err != nil {
			t.Fatal(err)
		}
		r.annotate(a.Seq, a.By)
	}
	r.close(0)

	for _, name := range []string{"raw-000000000001.jsonl", "ann-000000000001.jsonl"} {
		want := map[string]string{"raw-000000000001.jsonl": raw, "ann-000000000001.jsonl": ann}[name]
		if got := read(dir, name); got != want {
			t.Errorf("%s is not what the recorder writes:\n got %q\nwant %q", name, got, want)
		}
	}
}
