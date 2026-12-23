package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"go.uber.org/goleak"
)

func recordedLine(n int) string {
	return fmt.Sprintf(`{"timestamp":1760000000,"label":"H1","tail":"N%05d","flight":"XX%04d","text":"MADE UP %04d"}`, n, n, n)
}

func recordingFiles(dir string) (raw, ann []string) {
	raw, _ = filepath.Glob(filepath.Join(dir, "recording", "raw-*.jsonl"))
	ann, _ = filepath.Glob(filepath.Join(dir, "recording", "ann-*.jsonl"))
	return raw, ann
}

// A line intake drops is recorded, with no entry in the sidecar; one that goes
// through is recorded and gets one.
func TestRecorderBeforeIntake(t *testing.T) {
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{{Annotate: annotators.AnnotateStep{Label: annotators.LabelAnnotator{Enabled: true}}}}})
	testutil.OpenDB(t, "")
	closeDBAtEnd(t)
	testutil.ResetStats(t)
	defer app.SetDiskFree(func(string) (uint64, error) { return 100 << 30, nil })()
	dir := t.TempDir()
	lines := app.NewLines()
	lines.Configure(filepath.Join(dir, "recording"), 1)
	defer lines.Close()
	q := app.NewMessageQueue(10)
	q.Lines = lines
	p := app.NewPipeline(config.Active.Steps, q.State)
	p.WithLines(lines)
	process := func(item core.APMessageQeueueItem) { p.Process(item) }
	dropped := `{"timestamp":1760000001,"label":"Q0","tail":"N00009"}`
	app.Ingest("test", "", []byte(dropped), q, process)
	app.Ingest("test", "", []byte(recordedLine(2)), q, process)
	raw, ann := recordingFiles(dir)
	if len(raw) != 1 || len(ann) != 1 {
		t.Fatalf("files %v %v", raw, ann)
	}
	data, err := os.ReadFile(raw[0])
	if err != nil {
		t.Fatal(err)
	}
	if want := dropped + "\n" + recordedLine(2) + "\n"; string(data) != want {
		t.Errorf("raw:\n%s", data)
	}
	sidecar, err := os.ReadFile(ann[0])
	if err != nil {
		t.Fatal(err)
	}
	var entry struct {
		Seq int64
		By  app.Annotations
	}
	// The first line of the segment has a marker of where it came from, which is
	// not an annotation; the dropped line has no entry of its own.
	entries := strings.Split(strings.TrimSpace(string(sidecar)), "\n")
	if len(entries) != 2 || entries[0] != `{"seq":1,"src":"test","tag":""}` {
		t.Fatalf("the sidecar holds:\n%s", sidecar)
	}
	if err := json.Unmarshal([]byte(entries[1]), &entry); err != nil {
		t.Fatal(err)
	}
	got := entry.By["LabelAnnotator"]
	if entry.Seq != 2 || got.Hash == "" || len(got.Fields) == 0 {
		t.Errorf("entry %+v", entry)
	}
	// The ring has both lines, and the annotation of the second only.
	ring := lines.Ring()
	if len(ring) != 2 || ring[0].Ann != nil || ring[1].Ann["LabelAnnotator"].Hash != got.Hash {
		t.Errorf("ring %+v", ring)
	}
}

// With the default config nothing is recorded and no folder is made, and the
// ring holds the last 1,000 lines, through a restart of the run.
func TestRecordingOffByDefault(t *testing.T) {
	useProgramGlobals(t)
	webhook := testutil.NewFakeServer(t)
	dir := t.TempDir()
	host := app.NewHost(app.HostOptions{Listen: app.ListenOff, ConfigDir: dir})
	t.Cleanup(host.Close)
	if err := host.Start(context.Background(), webhookConfig(webhook.URL, 1), dir, "off.yaml"); err != nil {
		t.Fatal(err)
	}
	sendOne(t, host, webhook)
	host.Stop()
	if _, err := os.Stat(filepath.Join(dir, "recording")); !os.IsNotExist(err) {
		t.Errorf("a recording folder was made: %v", err)
	}
	if s := host.Status().Recording; s.Enabled || s.Paused != nil || s.Lines != 0 || s.Bytes != 0 || s.From != nil || s.To != nil {
		t.Errorf("status %+v", s)
	}
	if ring := host.RawLines(); len(ring) != 1 || !strings.Contains(string(ring[0].Line), "MADE UP") {
		t.Errorf("the ring after one line: %+v", ring)
	}
}

// The ring holds the last 1,000 lines whether or not anything is recorded, and
// a line from standard input is in it.
func TestRawRingAlwaysOn(t *testing.T) {
	host := app.NewHost(app.HostOptions{Listen: app.ListenOff, ConfigDir: t.TempDir()})
	t.Cleanup(host.Close)
	for i := 1; i <= 1100; i++ {
		add := host.AddRawLine
		if i == 1100 {
			add = host.AddUnrecordedRawLine
		}
		if seq := add([]byte(recordedLine(i))); seq != int64(i) {
			t.Fatalf("line %d is numbered %d", i, seq)
		}
	}
	ring := host.RawLines()
	if len(ring) != 1000 || ring[0].Seq != 101 || ring[999].Seq != 1100 {
		t.Fatalf("%d lines, %d to %d", len(ring), ring[0].Seq, ring[len(ring)-1].Seq)
	}
	if string(ring[0].Line) != recordedLine(101) || string(ring[999].Line) != recordedLine(1100) {
		t.Error("the ring holds other lines than the last 1,000")
	}
	if ring[0].At.IsZero() {
		t.Error("a line has no time")
	}
}

// Recording is on with the setting: the status counts it, the files are the
// lines as received, it goes on through a restart of the run with numbers that
// continue, no goroutine is left, and the segment replays with -replay.
func TestRecordingOnThroughRestarts(t *testing.T) {
	useProgramGlobals(t)
	defer app.SetDiskFree(func(string) (uint64, error) { return 100 << 30, nil })()
	webhook := testutil.NewFakeServer(t)
	dir := t.TempDir()
	cfg := strings.Replace(string(webhookConfig(webhook.URL, 1)), "LogLevel: warn}", "LogLevel: warn, Recording: {KeepMegabytes: 1}}", 1)
	before := goleak.IgnoreCurrent()
	host := app.NewHost(app.HostOptions{Listen: app.ListenOff, ConfigDir: dir})
	var first, second int64
	for run := 1; run <= 2; run++ {
		if err := host.Start(context.Background(), []byte(cfg), dir, "on.yaml"); err != nil {
			t.Fatal(err)
		}
		sendOne(t, host, webhook)
		ring := host.RawLines()
		if run == 1 {
			first = ring[len(ring)-1].Seq
		} else {
			second = ring[len(ring)-1].Seq
		}
		host.Stop()
	}
	if second <= first {
		t.Errorf("numbers went from %d to %d", first, second)
	}
	s := host.Status().Recording
	if !s.Enabled || s.Paused != nil || s.Lines != 2 || s.Bytes == 0 || s.From == nil || s.To == nil {
		t.Errorf("status %+v", s)
	}
	host.Close()
	webhook.CloseClientConnections()
	if err := goleak.Find(before, goleak.IgnoreAnyFunction("github.com/dlclark/regexp2/v2.runClock")); err != nil {
		t.Errorf("goroutines left after Start, Stop, Start, Stop with recording on: %v", err)
	}
	raw, _ := recordingFiles(dir)
	if len(raw) != 1 {
		t.Fatalf("segments %v: a restart of the run is not a restart of the recording", raw)
	}
	closeDBAtEnd(t)
	// What the two live runs counted is not the replay's.
	testutil.ResetStats(t)
	var out strings.Builder
	if code := app.Replay(raw[0], &out); code != 0 || !strings.Contains(out.String(), "lines read: 2") {
		t.Errorf("replay exit %d:\n%s", code, out.String())
	}
}

// 3000 is more than the setting allows.
func TestKeepMegabytesLimit(t *testing.T) {
	for _, c := range []struct {
		value string
		ok    bool
	}{{"0", true}, {"2000", true}, {"2001", false}, {"3000", false}, {"-1", false}} {
		lines, code := app.CheckBytes([]byte("ACARSProcessorSettings: {Recording: {KeepMegabytes: "+c.value+"}}\nSteps: []\n"), t.TempDir(), "limit.yaml")
		if (code == 0) != c.ok {
			t.Errorf("KeepMegabytes %s: exit %d, %q", c.value, code, lines)
		}
		if !c.ok && !strings.Contains(strings.Join(lines, "\n"), "Recording.KeepMegabytes") {
			t.Errorf("KeepMegabytes %s: the message does not name the setting: %q", c.value, lines)
		}
	}
}

// closeDBAtEnd closes the database the test opened, or a replay did, which
// nothing else closes.
func closeDBAtEnd(t *testing.T) {
	t.Helper()
	oldDB, oldPath := core.DB, core.SqlitePath
	t.Cleanup(func() {
		if sqlDB, err := core.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		core.DB, core.SqlitePath = oldDB, oldPath
	})
}

// Standard input is in the ring and never in the recording, whatever a feed is
// called: a feed of ACARS Hub named "stdin" is recorded.
func TestStdinIsNotRecorded(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.OpenDB(t, "")
	closeDBAtEnd(t)
	testutil.ResetStats(t)
	defer app.SetDiskFree(func(string) (uint64, error) { return 100 << 30, nil })()
	dir := t.TempDir()
	lines := app.NewLines()
	lines.Configure(filepath.Join(dir, "recording"), 1)
	defer lines.Close()
	q := app.NewMessageQueue(10)
	q.Lines = lines
	keep := func(core.APMessageQeueueItem) {}
	app.ReadStdin(strings.NewReader(recordedLine(1)+"\n"), q)
	app.Ingest("test", "", []byte(recordedLine(2)), q, keep)
	app.Ingest("stdin", "tag", []byte(recordedLine(3)), q, keep)
	ring := lines.Ring()
	if len(ring) != 3 {
		t.Fatalf("the ring holds %d lines", len(ring))
	}
	raw, _ := recordingFiles(dir)
	if len(raw) != 1 {
		t.Fatalf("segments %v", raw)
	}
	var recorded strings.Builder
	for _, name := range raw {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		recorded.Write(data)
	}
	if want := recordedLine(2) + "\n" + recordedLine(3) + "\n"; recorded.String() != want {
		t.Errorf("recorded:\n%s", recorded.String())
	}
	if s := lines.Status(); s.Lines != 2 {
		t.Errorf("status counts %d lines", s.Lines)
	}
}

// A dry run records nothing, though the setting is on.
func TestDryRunRecordsNothing(t *testing.T) {
	useProgramGlobals(t)
	core.DryRun = true
	t.Cleanup(func() { core.DryRun = false })
	webhook := testutil.NewFakeServer(t)
	dir := t.TempDir()
	cfg := strings.Replace(string(webhookConfig(webhook.URL, 1)), "LogLevel: warn}", "LogLevel: warn, Recording: {KeepMegabytes: 1}}", 1)
	host := app.NewHost(app.HostOptions{Listen: app.ListenOff, ConfigDir: dir})
	t.Cleanup(host.Close)
	if err := host.Start(context.Background(), []byte(cfg), dir, "dry.yaml"); err != nil {
		t.Fatal(err)
	}
	host.AddRawLine([]byte(recordedLine(1)))
	host.Stop()
	if _, err := os.Stat(filepath.Join(dir, "recording")); !os.IsNotExist(err) {
		t.Errorf("a recording folder was made: %v", err)
	}
	if s := host.Status().Recording; s.Enabled || s.Lines != 0 {
		t.Errorf("status %+v", s)
	}
}

// With too little disk the status says recording is paused, in its recording
// and in its warnings.
func TestRecordingPausedShownInStatus(t *testing.T) {
	useProgramGlobals(t)
	defer app.SetDiskFree(func(string) (uint64, error) { return 1 << 20, nil })()
	webhook := testutil.NewFakeServer(t)
	dir := t.TempDir()
	cfg := strings.Replace(string(webhookConfig(webhook.URL, 1)), "LogLevel: warn}", "LogLevel: warn, Recording: {KeepMegabytes: 1}}", 1)
	host := app.NewHost(app.HostOptions{Listen: app.ListenOff, ConfigDir: dir})
	t.Cleanup(host.Close)
	if err := host.Start(context.Background(), []byte(cfg), dir, "low.yaml"); err != nil {
		t.Fatal(err)
	}
	host.AddRawLine([]byte(recordedLine(1)))
	st := host.Status()
	if !st.Recording.Enabled || st.Recording.Paused == nil || !strings.Contains(*st.Recording.Paused, "1 GiB") || st.Recording.Lines != 0 {
		t.Fatalf("recording %+v", st.Recording)
	}
	if !slices.ContainsFunc(st.Warnings, func(w string) bool { return strings.Contains(w, *st.Recording.Paused) }) {
		t.Errorf("warnings %q do not say why recording is paused", st.Warnings)
	}
	host.Stop()
}

// A start that fails must not leave the status saying the recording is on.
func TestFailedStartRecordingReadsOff(t *testing.T) {
	useProgramGlobals(t)
	defer app.SetDiskFree(func(string) (uint64, error) { return 100 << 30, nil })()
	dir := t.TempDir()
	cfg := strings.Replace(string(brokenDBConfig(t, dir)), "LogLevel: warn,", "LogLevel: warn, Recording: {KeepMegabytes: 1},", 1)
	host := app.NewHost(app.HostOptions{Listen: app.ListenOff, ConfigDir: dir})
	t.Cleanup(host.Close)
	heard, stop := host.HearStatus()
	defer stop()
	if err := host.Start(context.Background(), []byte(cfg), dir, "broken.yaml"); err == nil {
		t.Fatal("the broken config started")
	}
	if s := host.Status(); s.Recording.Enabled || host.RecordingOpen() || s.Recording.Paused != nil || s.Run.State != app.RunFailed || len(s.Run.Lines) == 0 {
		t.Errorf("recording %+v, run %+v", s.Recording, s.Run)
	}
	failedStatusSaysRecordingOff(t, heard())
}

// failedStatusSaysRecordingOff checks what an open page was sent: the status
// that says the run failed must itself say the recording is off, as nothing
// publishes again after it.
func failedStatusSaysRecordingOff(t *testing.T, published []app.Status) {
	t.Helper()
	failed := 0
	for _, s := range published {
		if s.Run.State != app.RunFailed {
			continue
		}
		failed++
		if s.Recording.Enabled {
			t.Errorf("the status published for the failed start says the recording is on: %+v", s.Recording)
		}
	}
	if failed == 0 {
		t.Errorf("no status of a failed run was published among %d", len(published))
	}
}

// A start that never gets as far as running, on a config that does not parse,
// closes the recording an earlier run left set, and its segment.
func TestUnparsableConfigStartClosesRecording(t *testing.T) {
	useProgramGlobals(t)
	defer app.SetDiskFree(func(string) (uint64, error) { return 100 << 30, nil })()
	webhook := testutil.NewFakeServer(t)
	dir := t.TempDir()
	cfg := strings.Replace(string(webhookConfig(webhook.URL, 1)), "LogLevel: warn}", "LogLevel: warn, Recording: {KeepMegabytes: 1}}", 1)
	host := app.NewHost(app.HostOptions{Listen: app.ListenOff, ConfigDir: dir})
	t.Cleanup(host.Close)
	if err := host.Start(context.Background(), []byte(cfg), dir, "ok.yaml"); err != nil {
		t.Fatal(err)
	}
	host.AddRawLine([]byte(recordedLine(1)))
	host.Stop()
	heard, stop := host.HearStatus()
	defer stop()
	if err := host.Start(context.Background(), []byte("ACARSProcessorSettings: [unclosed"), dir, "bad.yaml"); err == nil {
		t.Fatal("the broken file started")
	}
	if s := host.Status(); s.Recording.Enabled || host.RecordingOpen() || s.Recording.Paused != nil || s.Run.State != app.RunFailed {
		t.Errorf("recording %+v, run %+v, open %v", s.Recording, s.Run, host.RecordingOpen())
	}
	failedStatusSaysRecordingOff(t, heard())
}

// A write that fails pauses the recording, and the status and the warnings say
// why; the next write that works clears both.
func TestRecordingWriteFailurePausesAndClears(t *testing.T) {
	useProgramGlobals(t)
	defer app.SetDiskFree(func(string) (uint64, error) { return 100 << 30, nil })()
	webhook := testutil.NewFakeServer(t)
	dir := t.TempDir()
	cfg := strings.Replace(string(webhookConfig(webhook.URL, 1)), "LogLevel: warn}", "LogLevel: warn, Recording: {KeepMegabytes: 1}}", 1)
	host := app.NewHost(app.HostOptions{Listen: app.ListenOff, ConfigDir: dir})
	t.Cleanup(host.Close)
	if err := host.Start(context.Background(), []byte(cfg), dir, "fail.yaml"); err != nil {
		t.Fatal(err)
	}
	host.AddRawLine([]byte(recordedLine(1)))
	host.BreakRecording()
	host.AddRawLine([]byte(recordedLine(2)))
	st := host.Status()
	if !st.Recording.Enabled || st.Recording.Paused == nil || !strings.Contains(*st.Recording.Paused, "cannot be written") || st.Recording.Lines != 1 {
		t.Fatalf("recording %+v", st.Recording)
	}
	if !slices.ContainsFunc(st.Warnings, func(w string) bool { return strings.Contains(w, *st.Recording.Paused) }) {
		t.Errorf("warnings %q do not say why recording is paused", st.Warnings)
	}
	// Not before the wait is over.
	host.AddRawLine([]byte(recordedLine(3)))
	if s := host.Status().Recording; s.Paused == nil || s.Lines != 1 {
		t.Errorf("recording %+v: written during the wait", s)
	}
	host.RecordingClockAhead(time.Hour)
	host.AddRawLine([]byte(recordedLine(4)))
	st = host.Status()
	if st.Recording.Paused != nil || st.Recording.Lines != 2 {
		t.Errorf("recording %+v after a write that worked", st.Recording)
	}
	if slices.ContainsFunc(st.Warnings, func(w string) bool { return strings.Contains(w, "Recording is paused") }) {
		t.Errorf("warnings %q still say recording is paused", st.Warnings)
	}
	host.Stop()
}

// A config with the recording off closes the segment at once and writes no
// more, keeps the files, and the status says how much is kept.
func TestRecordingOffKeepsFiles(t *testing.T) {
	useProgramGlobals(t)
	defer app.SetDiskFree(func(string) (uint64, error) { return 100 << 30, nil })()
	webhook := testutil.NewFakeServer(t)
	dir := t.TempDir()
	on := strings.Replace(string(webhookConfig(webhook.URL, 1)), "LogLevel: warn}", "LogLevel: warn, Recording: {KeepMegabytes: 1}}", 1)
	host := app.NewHost(app.HostOptions{Listen: app.ListenOff, ConfigDir: dir})
	t.Cleanup(host.Close)
	if err := host.Start(context.Background(), []byte(on), dir, "on.yaml"); err != nil {
		t.Fatal(err)
	}
	host.AddRawLine([]byte(recordedLine(1)))
	host.AddRawLine([]byte(recordedLine(2)))
	if !host.RecordingOpen() {
		t.Fatal("no segment is open with the recording on")
	}
	before := host.Status().Recording
	host.Stop()
	if err := host.Start(context.Background(), webhookConfig(webhook.URL, 1), dir, "off.yaml"); err != nil {
		t.Fatal(err)
	}
	if host.RecordingOpen() {
		t.Error("a segment is still open with the recording off")
	}
	host.AddRawLine([]byte(recordedLine(3)))
	raw, _ := recordingFiles(dir)
	if len(raw) != 1 {
		t.Fatalf("segments %v: the files were not kept", raw)
	}
	data, err := os.ReadFile(raw[0])
	if err != nil || strings.Count(string(data), "\n") != 2 {
		t.Errorf("the segment holds %q (%v): a line was written after the recording was turned off", data, err)
	}
	s := host.Status().Recording
	if s.Enabled || s.Paused != nil || s.Lines != 2 || s.Bytes != before.Bytes || s.From == nil || s.To == nil {
		t.Errorf("status %+v, before %+v", s, before)
	}
	host.Stop()
}
