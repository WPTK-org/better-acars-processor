package app_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// diskSpace is what the recorder is told is free, which a test changes.
type diskSpace struct{ free atomic.Uint64 }

func (d *diskSpace) set(bytes uint64) { d.free.Store(bytes) }

// useDisk makes the recorder read the free space from d, and returns it with a
// lot free.
func useDisk(t *testing.T) *diskSpace {
	t.Helper()
	d := &diskSpace{}
	d.set(100 << 30)
	t.Cleanup(app.SetDiskFree(func(string) (uint64, error) { return d.free.Load(), nil }))
	return d
}

// annotation reads the text of an annotation as the sidecar holds it.
func annotation(t *testing.T, text string) app.Annotations {
	t.Helper()
	var ann app.Annotations
	if err := json.Unmarshal([]byte(text), &ann); err != nil {
		t.Fatal(err)
	}
	return ann
}

// The recorder writes a segment of numbers one after the other, and the reader
// numbers by place: after a pause for the disk, every line of the segment that
// follows is replayed under the number it was recorded under, with its own
// annotation, and its row names that number.
func TestReplayAfterRecorderPauseKeepsNumbers(t *testing.T) {
	disk := useDisk(t)
	r := newReplayEnv(t, distanceConfig, nil)
	host := r.e.host
	hash := tarHash(t, distanceConfig)
	host.ConfigureRecording(1)
	// Far (25 nm) lines are filtered by the distance filter, near (3 nm) pass.
	add := func(n int, nm float64) {
		host.AddRingLine(replayLine(n, "ABCDEFGHIJ"), annotation(t, tarAnnotation(hash, nm)))
	}
	add(1, 25)
	add(2, 3)
	add(3, 25)
	// The disk is low for the next three numbers: they are not recorded.
	disk.set(1 << 20)
	host.RecordingClockAhead(time.Hour)
	add(4, 3)
	add(5, 3)
	add(6, 3)
	disk.set(100 << 30)
	host.RecordingClockAhead(2 * time.Hour)
	add(7, 3)
	add(8, 25)
	add(9, 3)
	host.ConfigureRecording(0)

	if raw, _ := recordingFiles(r.e.dir); len(raw) != 2 {
		t.Fatalf("the segments are %v, want two", raw)
	}
	job, result := r.replay(`{"range":"all"}`)
	if job["state"] != "done" || number(totalsOf(t, result, "running")["read"]) != 6 {
		t.Fatalf("job %v result %v", job, result)
	}
	if source := result["source"].(map[string]any); number(source["unnumbered"]) != 0 {
		t.Errorf("source %v", source)
	}
	_, rows := r.rows("?change=all&limit=100")
	state := map[int]string{}
	for _, row := range rows {
		seq := number(row["seq"])
		state[seq] = row["outcome"].(map[string]any)["state"].(string)
		if want := fmt.Sprintf("r%d", seq); row["id"] != want {
			t.Errorf("row of line %d has the id %v, want %s", seq, row["id"], want)
		}
	}
	want := map[int]string{1: "filtered", 2: "wouldsend", 3: "filtered", 7: "wouldsend", 8: "filtered", 9: "wouldsend"}
	if len(state) != len(want) {
		t.Fatalf("rows %v, want %v", state, want)
	}
	for seq, s := range want {
		if state[seq] != s {
			t.Errorf("line %d: %q, want %q (its own annotation)", seq, state[seq], s)
		}
	}
}

// With the recording off and an earlier one kept in the folder, a replay runs
// over what is kept, and the status says how much that is.
func TestReplayRunsOverAKeptRecording(t *testing.T) {
	useDisk(t)
	r := newReplayEnv(t, replayConfig, nil)
	host := r.e.host
	host.ConfigureRecording(1)
	for i, text := range replayTexts {
		host.AddRawLine([]byte(replayLine(i+1, text)))
	}
	host.ConfigureRecording(0)

	status := host.Status().Recording
	if status.Enabled || status.Lines != len(replayTexts) || status.Bytes == 0 || status.From == nil {
		t.Fatalf("the status says %+v of the kept recording", status)
	}
	job, result := r.replay(`{"range":"all"}`)
	source, _ := result["source"].(map[string]any)
	if job["state"] != "done" || number(source["lines"]) != status.Lines {
		t.Errorf("job %v source %v, want %d lines", job, source, status.Lines)
	}
	if after := host.Status().Recording; after.Enabled != status.Enabled || after.Lines != status.Lines || after.Bytes != status.Bytes {
		t.Errorf("the replay changed the recording status: %+v, was %+v", after, status)
	}
}

// Copies of a block from two sources are held apart, as they are live: a replay
// of the recording gives the same number of messages as the lines gave when they
// came in.
func TestReplayHoldsBlocksBySource(t *testing.T) {
	useDisk(t)
	text := strings.Replace(replayConfig, "LogLevel: warn", "LogLevel: warn\n  ACARSHub:\n    Intake:\n      WaitForLongestSeconds: 30", 1)
	block := func(body string) string {
		return `{"timestamp":1600000000,"tail":"N00001","label":"81","msgno":"M01A","text":"` + body + `"}`
	}
	sent := []struct{ source, line string }{{"receiver-a", block("ABCD")}, {"receiver-b", block("ABCDE")}, {"receiver-a", block("ABCDEF")}}

	// Live: two messages, one for each source's longest copy.
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{
		ACARSHub: core.ACARSHubConfig{Intake: core.IntakeConfig{WaitForLongestSeconds: 30}},
	}})
	testutil.OpenDB(t, "")
	closeDBAtEnd(t)
	testutil.ResetStats(t)
	q := app.NewMessageQueue(10)
	live := 0
	for _, s := range sent {
		app.Ingest(s.source, "", []byte(s.line), q, func(core.APMessageQeueueItem) { live++ })
	}
	q.Hold.Flush()
	if live != 2 {
		t.Fatalf("%d messages live, want 2", live)
	}

	r := newReplayEnv(t, text, nil)
	r.e.host.ConfigureRecording(1)
	for _, s := range sent {
		r.e.host.AddRawLineFrom(s.source, "", []byte(s.line))
	}
	r.e.host.ConfigureRecording(0)
	job, result := r.replay(`{"range":"all"}`)
	running := totalsOf(t, result, "running")
	if job["state"] != "done" || number(running["read"]) != 3 || number(running["wouldSendTotal"]) != live || number(running["intakeTotal"]) != 1 {
		t.Errorf("job %v totals %v, want %d messages and the shorter copy of one source dropped", job, running, live)
	}
}

// A step that filters on the tag of the connection a line came from passes and
// filters the lines of a replay as it did the lines live.
func TestReplayFilterOnSourceTag(t *testing.T) {
	useDisk(t)
	text := strings.Replace(replayConfig, "Steps:\n", "Steps:\n  - Filter:\n      Builtin:\n        Fields:\n          - {Field: ACARSProcessor.SourceTag, Op: eq, Value: east}\n", 1)
	tags := []string{"east", "west", "east", "", "east", "west"}

	// Live: the same lines and the same filter, through the pipeline of a run.
	steps := []config.ProcessingStep{
		{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{Fields: []filters.FieldCondition{{Field: core.ACARSProcessorPrefix + "SourceTag", Op: "eq", Value: "east"}}}}},
		{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{MinTextLength: 3}}},
		{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{MaxTextLength: 9}}},
		{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: "http://127.0.0.1:9/hook", PayloadGoTemplate: "x"}}},
	}
	testutil.UseConfig(t, config.Config{Steps: steps})
	testutil.OpenDB(t, "")
	closeDBAtEnd(t)
	testutil.ResetStats(t)
	q := app.NewMessageQueue(10)
	t.Cleanup(q.State.Close)
	p := app.NewPipeline(config.Active.Steps, q.State)
	p.NoSend = true
	for i, tag := range tags {
		app.Ingest("receiver", tag, []byte(replayLine(i+1, "ABCDEFGH")), q, func(item core.APMessageQeueueItem) { p.Process(item) })
	}
	q.Hold.Flush()
	live := 0
	for _, n := range app.WouldSend.Snapshot() {
		live += int(n)
	}
	if live != 3 {
		t.Fatalf("%d lines would be sent live, want 3 of the 6 (those of the tag east)", live)
	}

	r := newReplayEnv(t, text, nil)
	r.e.host.ConfigureRecording(1)
	for i, tag := range tags {
		r.e.host.AddRawLineFrom("receiver", tag, []byte(replayLine(i+1, "ABCDEFGH")))
	}
	r.e.host.ConfigureRecording(0)
	job, result := r.replay(`{"range":"all"}`)
	running := totalsOf(t, result, "running")
	if job["state"] != "done" || number(running["read"]) != len(tags) || number(running["filteredTotal"]) != len(tags)-live || number(running["wouldSendTotal"]) != live {
		t.Fatalf("job %v totals %v, want %d of the %d kept, as live", job, running, live, len(tags))
	}
	_, rows := r.rows("?change=all&limit=100")
	for _, row := range rows {
		seq := number(row["seq"])
		if got := row["source"]; got != tags[seq-1] {
			t.Errorf("line %d has the tag %q in the replay, was %q", seq, got, tags[seq-1])
		}
	}
}

// The sidecar holds a marker where the source or the tag changes, and for the
// first line of a segment: not one for every line. The raw file is only the lines.
func TestRecorderWritesOneMarkerPerRun(t *testing.T) {
	disk := useDisk(t)
	r := newReplayEnv(t, replayConfig, nil)
	host := r.e.host
	host.ConfigureRecording(1)
	for _, from := range []struct{ source, tag string }{
		{"a", "t"}, {"a", "t"}, {"a", "t"}, // one run
		{"b", "t"}, {"b", "t"}, // another source
		{"b", "u"}, {"b", "u"}, // another tag
		{"a", "t"}, // and back
	} {
		host.AddRawLineFrom(from.source, from.tag, []byte(replayLine(1, "ABCDEFGH")))
	}
	disk.set(1 << 20)
	host.RecordingClockAhead(time.Hour)
	host.AddRawLineFrom("a", "t", []byte(replayLine(1, "ABCDEFGH")))
	disk.set(100 << 30)
	host.RecordingClockAhead(2 * time.Hour)
	// The first line of the next segment has a marker, though it is of the run before.
	host.AddRawLineFrom("a", "t", []byte(replayLine(1, "ABCDEFGH")))
	host.AddRawLineFrom("a", "t", []byte(replayLine(1, "ABCDEFGH")))
	host.ConfigureRecording(0)

	raw, ann := recordingFiles(r.e.dir)
	if len(raw) != 2 || len(ann) != 2 {
		t.Fatalf("files %v %v", raw, ann)
	}
	read := func(path string) []string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	if got := read(ann[0]); len(got) != 4 ||
		got[0] != `{"seq":1,"src":"a","tag":"t"}` || got[1] != `{"seq":4,"src":"b","tag":"t"}` ||
		got[2] != `{"seq":6,"src":"b","tag":"u"}` || got[3] != `{"seq":8,"src":"a","tag":"t"}` {
		t.Errorf("the first segment's sidecar: %q", got)
	}
	if got := read(ann[1]); len(got) != 1 || got[0] != `{"seq":10,"src":"a","tag":"t"}` {
		t.Errorf("the second segment's sidecar: %q", got)
	}
	for _, file := range raw {
		for _, line := range read(file) {
			if strings.Contains(line, `"src"`) || strings.Contains(line, `"tag"`) {
				t.Errorf("the raw file holds a marker: %s", line)
			}
		}
	}
	if got := len(read(raw[0])); got != 8 {
		t.Errorf("the raw file has %d lines, want 8", got)
	}
}

// A segment with no marker, as every one written before the markers, replays
// with an empty source and tag, and its lines still load.
func TestReplayOfASegmentWithoutMarkers(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	job, result := r.replay(`{"range":"all"}`)
	if job["state"] != "done" || number(totalsOf(t, result, "running")["read"]) != len(replayLines()) {
		t.Errorf("job %v result %v", job, result)
	}
}
