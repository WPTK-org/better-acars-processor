package app_test

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// canaryConfig points every URL at server and every path inside canary, the way
// a config that tried to reach out would. A replay of it must reach nothing.
func canaryConfig(server, tcp, canary string) string {
	path := func(name string) string { return filepath.ToSlash(filepath.Join(canary, name)) }
	return fmt.Sprintf(`ACARSProcessorSettings:
  LogLevel: warn
  PublicKillSwitchFile: %[3]s
  ReferenceDataDirectory: %[4]s
  Database:
    Enabled: true
    Type: sqlite
    SQLiteDatabasePath: %[5]s
  Recording:
    KeepMegabytes: 5
Steps:
  - Annotate:
      Tar1090:
        URL: %[1]s
      ADSBdb:
        Enabled: true
        URL: %[1]s
      FAA:
        Enabled: true
        URL: %[1]s
      GroundStation:
        File: %[7]s
      Watchlist:
        CacheFile: %[9]s
        URL: %[1]s
      LLM:
        URL: %[1]s
        Model: made-up
        UserPrompt: Is this made up?
        MessageTextLeavesThisMachine: true
  - Filter:
      LLM:
        URL: %[1]s
        Model: made-up
        UserPrompt: Is this made up?
        MessageTextLeavesThisMachine: true
  - Send:
      Webhook:
        URL: %[1]s/hook
        PayloadGoTemplate: x
      JSONLines:
        Path: %[10]s
      Forward:
        Address: %[2]s
      MQTT:
        Broker: mqtt://%[2]s
      Apprise:
        URL: %[1]s/apprise
`, server, tcp, path("kill"), path("reference"), path("messages.db"), path("faa.zip"), path("stations.csv"), path("watch.csv"), path("watch-cache.csv"), path("out.jsonl"))
}

// listenAndCount accepts connections and counts them.
func listenAndCount(t *testing.T) (address string, count *atomic.Int64) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	count = new(atomic.Int64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			count.Add(1)
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		<-done
	})
	return l.Addr().String(), count
}

// A config that points every URL at a server and every path at a file that is
// not there is replayed and previewed, and nothing is requested, connected to or
// written.
func TestReplayChildSandboxCanary(t *testing.T) {
	server := testutil.NewFakeServer(t)
	tcp, connections := listenAndCount(t)
	canary := filepath.Join(t.TempDir(), "canary")
	text := canaryConfig(server.URL, tcp, canary)
	if lines, exit := app.CheckBytes([]byte(text), t.TempDir(), "canary"); exit != 0 {
		t.Fatalf("the canary config does not pass the check: %v", lines)
	}
	r := newReplayEnv(t, text, replayLines())
	r.e.host.SetPreviewTimes(20*time.Millisecond, time.Millisecond)
	// A draft that changes a step, so that both children run.
	r.draftOps(`[{"op":"set","path":["Steps",1,"Filter","Builtin","MinTextLength"],"value":2}]`)
	for _, line := range replayLines() {
		r.e.host.AddRingLine(line, nil)
	}
	r.draftOps(`[{"op":"set","path":["Steps",1,"Filter","Builtin","MinTextLength"],"value":3}]`)

	job, result := r.replay(`{"range":"all"}`)
	if job["state"] != "done" || result == nil {
		t.Fatalf("the replay did not run: %v", job)
	}
	running, draft := totalsOf(t, result, "running"), totalsOf(t, result, "draft")
	if number(running["read"]) != 6 || number(draft["read"]) != 6 {
		t.Errorf("read %v and %v lines", running["read"], draft["read"])
	}
	// The model's filter is not asked, and says so.
	if got := running["notChecked"].(map[string]any); number(got["s2"]) != 6 {
		t.Errorf("not checked: %v", got)
	}
	if got := running["annotatorSkipped"].([]any); len(got) != 1 || got[0] != "s1" {
		t.Errorf("annotator skipped: %v", got)
	}

	// Run the preview over the same lines: one more helper, for the last write.
	before := r.e.host.PreviewChildren()
	r.draftOps(`[{"op":"set","path":["Steps",1,"Filter","Builtin","MinTextLength"],"value":4}]`)
	last := r.rev()
	waitFor(t, "the preview of the last write", func() bool {
		return r.e.host.PreviewChildren() > before && previewIs(r, last, "done")
	})

	if got := server.All(); len(got) != 0 {
		t.Errorf("the server was asked %d times", len(got))
	}
	if n := connections.Load(); n != 0 {
		t.Errorf("%d connections to a receiver", n)
	}
	if _, err := os.Stat(canary); !os.IsNotExist(err) {
		t.Errorf("the canary folder was made: %v", err)
	}
	// Nothing was made beside the config either, but the recording's own files.
	entries, err := os.ReadDir(r.e.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		switch e.Name() {
		case "recording", "config.yaml", "config.draft.yaml", "auth.json":
		default:
			t.Errorf("a file the replay should not make: %s", e.Name())
		}
	}
}

// The helper's environment holds what it needs and the variables the config
// names, and nothing else of the program's.
func TestReplayChildEnvScrubbed(t *testing.T) {
	t.Setenv("BAP_TEST_NAMED", "named")
	t.Setenv("BAP_TEST_UNNAMED", "secret")
	t.Setenv("BAP_TEST_DEFAULTED", "defaulted")
	t.Setenv("GODEBUG", "madeup=1")
	t.Setenv("LD_PRELOAD", "/made/up.so")
	text := replayConfig + "# ${BAP_TEST_COMMENTED} is read too, as the loader does.\n" +
		"Extra: ${BAP_TEST_DEFAULTED:-x} and ${BAP_TEST_NAMED} and ${GODEBUG} and ${LD_PRELOAD}\n"
	got := app.ChildEnvironment([]byte(text))
	allowed := []string{"PATH", "SYSTEMROOT", "TZ", "GOMEMLIMIT", "BAP_TEST_NAMED", "BAP_TEST_DEFAULTED", "BAP_TEST_COMMENTED"}
	names := map[string]string{}
	for _, entry := range got {
		name, value, _ := strings.Cut(entry, "=")
		if !slices.ContainsFunc(allowed, func(a string) bool { return strings.EqualFold(a, name) }) {
			t.Errorf("the environment holds %s", name)
		}
		names[strings.ToUpper(name)] = value
	}
	if names["BAP_TEST_NAMED"] != "named" || names["BAP_TEST_DEFAULTED"] != "defaulted" || names["GOMEMLIMIT"] != "512MiB" {
		t.Errorf("environment: %v", got)
	}
	if _, ok := names["BAP_TEST_UNNAMED"]; ok {
		t.Error("a variable the config does not name was passed on")
	}
	// A variable the config names that changes how the program runs is not.
	for _, name := range []string{"GODEBUG", "LD_PRELOAD"} {
		if _, ok := names[name]; ok {
			t.Errorf("%s was passed on", name)
		}
	}

	// And what the Host really starts the helper with.
	r := newReplayEnv(t, text, replayLines())
	var mu sync.Mutex
	var env []string
	r.e.host.OnChildStart(func(cmd *exec.Cmd) { mu.Lock(); env = slices.Clone(cmd.Env); mu.Unlock() }, nil)
	r.replay(`{"range":"all"}`)
	mu.Lock()
	defer mu.Unlock()
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if !slices.ContainsFunc(allowed, func(a string) bool { return strings.EqualFold(a, name) }) {
			t.Errorf("the helper was started with %s", name)
		}
	}
	for _, want := range []string{"PATH", "GOMEMLIMIT", "BAP_TEST_NAMED"} {
		if !slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(strings.ToUpper(e), want+"=") }) {
			t.Errorf("the helper's environment lacks %s: %v", want, env)
		}
	}
}

// What the helper is given is a header and as many lines as it says; it ends
// when its input does, whatever the reason.
func TestReplayChildEndsWithItsInput(t *testing.T) {
	run := func(input string) (output string, err error) {
		cmd := exec.Command(os.Args[0], app.ChildArg)
		cmd.Env = []string{}
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.Output()
		return string(out), err
	}
	header := func(lines int) string {
		data, _ := json.Marshal(map[string]any{"config": []byte(replayConfig), "dir": ".", "mode": "replay", "stepIds": []string{"s1", "s2", "s3"}, "lines": lines})
		return string(data) + "\n"
	}
	line := func(seq int) string {
		data, _ := json.Marshal(app.RawLine{Seq: int64(seq), Line: []byte(replayLine(seq, "ABCDEFGH"))})
		return string(data) + "\n"
	}
	// All of it: totals come last.
	out, err := run(header(2) + line(1) + line(2))
	if err != nil || !strings.Contains(out, `"totals"`) || strings.Count(out, `"row"`) != 2 {
		t.Errorf("a whole bundle: %v\n%s", err, out)
	}
	// Cut off: no totals, and the helper says why.
	out, err = run(header(5) + line(1) + line(2))
	if err == nil || strings.Contains(out, `"totals"`) || !strings.Contains(out, `"failed":"input"`) {
		t.Errorf("a cut bundle: %v\n%s", err, out)
	}
	// Nothing but a bad header.
	for name, input := range map[string]string{
		"not JSON":    "no\n",
		"empty":       "",
		"bad mode":    strings.Replace(header(0), `"replay"`, `"other"`, 1),
		"bad step id": strings.Replace(header(0), `"s1"`, `"x1"`, 1),
		"too long":    strings.Repeat("x", 5<<20) + "\n",
	} {
		out, err := run(input)
		if err == nil || !strings.Contains(out, `"failed":"header"`) {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
	// A config that does not load, and step ids that do not match its steps.
	out, err = run(strings.Replace(header(0), `"stepIds":["s1","s2","s3"]`, `"stepIds":["s1"]`, 1))
	if err == nil || !strings.Contains(out, `"failed":"config"`) {
		t.Errorf("wrong step ids: %v\n%s", err, out)
	}
	// A line that is not of the bundle's kind.
	out, err = run(header(1) + "not JSON\n")
	if err == nil || !strings.Contains(out, `"failed":"input"`) {
		t.Errorf("a bad bundle line: %v\n%s", err, out)
	}
}

// The helper ends when nobody reads what it writes, though its input is still
// open and still fed: a host that went away without closing the pipe it feeds.
func TestReplayChildEndsWhenItsReaderIsGone(t *testing.T) {
	cmd := exec.Command(os.Args[0], app.ChildArg)
	cmd.Env = []string{}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	header, _ := json.Marshal(map[string]any{"config": []byte(replayConfig), "dir": ".", "mode": "replay", "stepIds": []string{"s1", "s2", "s3"}, "lines": 1000000})
	// The reader goes at once; the writer goes on until the helper is gone.
	_ = stdout.Close()
	stop, fed := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(fed)
		w := bufio.NewWriter(stdin)
		_, _ = w.Write(append(header, '\n'))
		for seq := 1; ; seq++ {
			data, _ := json.Marshal(app.RawLine{Seq: int64(seq), Line: []byte(replayLine(seq%1000, "ABCDEFGH"))})
			select {
			case <-stop:
				return
			default:
			}
			if _, err := w.Write(append(data, '\n')); err != nil {
				return
			}
			if seq%50 == 0 && w.Flush() != nil {
				return
			}
		}
	}()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("the helper ended well with nobody reading")
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Error("the helper outlived its reader")
		t.Logf("helper ended: %v", <-done)
	}
	close(stop)
	<-fed
}

// A helper whose input never ends ends itself at its own watchdog, with its own
// exit code, whatever its host does.
func TestReplayChildWatchdog(t *testing.T) {
	cmd := exec.Command(os.Args[0], app.ChildArg)
	cmd.Env = []string{}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	header, _ := json.Marshal(map[string]any{"config": []byte(replayConfig), "dir": ".", "mode": "replay", "stepIds": []string{"s1", "s2", "s3"}, "lines": 5, "watchdogMs": 300})
	_, _ = stdin.Write(append(header, '\n'))
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 4 {
			t.Errorf("the helper ended with %v, want exit code 4", err)
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Error("the helper's watchdog did not end it")
		t.Logf("helper ended: %v", <-done)
	}
	_ = stdin.Close()
}

// Numbers that do not rise are an input the helper refuses: a line is one row.
func TestReplayChildRefusesRepeatedNumbers(t *testing.T) {
	header, _ := json.Marshal(map[string]any{"config": []byte(replayConfig), "dir": ".", "mode": "replay", "stepIds": []string{"s1", "s2", "s3"}, "lines": 2})
	line := func(seq int) string {
		data, _ := json.Marshal(app.RawLine{Seq: int64(seq), Line: []byte(replayLine(seq, "ABCDEFGH"))})
		return string(data) + "\n"
	}
	cmd := exec.Command(os.Args[0], app.ChildArg)
	cmd.Env = []string{}
	cmd.Stdin = strings.NewReader(string(header) + "\n" + line(3) + line(3))
	out, err := cmd.Output()
	if err == nil || !strings.Contains(string(out), `"failed":"input"`) || strings.Contains(string(out), `"totals"`) {
		t.Errorf("a repeated number: %v\n%s", err, out)
	}
}

// Blocks held for their longest copy go on at the end of the bundle: the helper
// has no clock to wait for.
func TestReplayChildFlushesHold(t *testing.T) {
	text := strings.Replace(replayConfig, "LogLevel: warn", "LogLevel: warn\n  ACARSHub:\n    Intake:\n      WaitForLongestSeconds: 30", 1)
	r := newReplayEnv(t, text, []string{
		`{"timestamp":1600000000,"tail":"N00001","label":"81","msgno":"M01A","text":"MADE UP"}`,
		`{"timestamp":1600000001,"tail":"N00001","label":"81","msgno":"M01A","text":"MADE UPS"}`,
	})
	job, result := r.replay(`{"range":"all"}`)
	running := totalsOf(t, result, "running")
	if job["state"] != "done" || number(running["read"]) != 2 || number(running["wouldSendTotal"]) != 1 || number(running["intakeTotal"]) != 1 {
		t.Errorf("job %v totals %v", job, running)
	}
}

// With a block always held, lines that make no row are told as soon as nothing
// can deliver them, not all at the end: the host does not keep a record of each
// meanwhile. A line that never touched the hold is told at once, a held one when
// the recorded time has passed its wait, so the lines the helper holds unsettled
// are those of one wait of recorded time, not those of the recording.
func TestReplayChildSettlesLinesWhileBlocksAreHeld(t *testing.T) {
	text := strings.Replace(replayConfig, "LogLevel: warn", "LogLevel: warn\n  ACARSHub:\n    Intake:\n      WaitForLongestSeconds: 5\n      DropLabels: [QQ]", 1)
	const blocks = 150
	var input strings.Builder
	header, _ := json.Marshal(map[string]any{"config": []byte(text), "dir": ".", "mode": "replay", "stepIds": []string{"s1", "s2", "s3"}, "lines": 2 * blocks})
	input.WriteString(string(header) + "\n")
	// A new block each second, so that one is always held, and after each a line
	// that intake drops.
	for i := 1; i <= blocks; i++ {
		for j, line := range []string{
			fmt.Sprintf(`{"timestamp":%d,"tail":"N%05d","label":"81","msgno":"M%02dA","text":"ABCDEFGH"}`, 1600000000+i, i, i),
			fmt.Sprintf(`{"timestamp":%d,"tail":"N%05d","label":"QQ","text":"ABCDEFGH"}`, 1600000000+i, i),
		} {
			data, _ := json.Marshal(app.RawLine{Seq: int64(2*i - 1 + j), Line: []byte(line)})
			input.Write(append(data, '\n'))
		}
	}
	cmd := exec.Command(os.Args[0], pendingArg)
	cmd.Env = []string{}
	cmd.Stdin = strings.NewReader(input.String())
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var most int
	if _, err := fmt.Sscanf(stderr.String(), "unsettled=%d", &most); err != nil {
		t.Fatalf("no count of unsettled lines: %q", stderr.String())
	}
	// A block is held for 5 seconds of recorded time, and one starts each second.
	if most > 10 {
		t.Errorf("the helper held %d lines unsettled at most, for a recording of %d lines", most, 2*blocks)
	}
	at := map[string]int{}
	for i, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		var o struct {
			Seen *int64 `json:"seen"`
			Row  *struct {
				Seq int64 `json:"seq"`
			} `json:"row"`
		}
		if json.Unmarshal([]byte(line), &o) != nil {
			t.Fatalf("not JSON: %s", line)
		}
		switch {
		case o.Seen != nil:
			at[fmt.Sprintf("seen%d", *o.Seen)] = i
		case o.Row != nil:
			at[fmt.Sprintf("row%d", o.Row.Seq)] = i
		}
	}
	// The last block is held until the end of the bundle. The first dropped line
	// is long settled by then.
	last, first := fmt.Sprintf("row%d", 2*blocks-1), "seen2"
	if _, ok := at[last]; !ok {
		t.Fatalf("no row for the last block: %v", at)
	}
	if got, ok := at[first]; !ok || got > at[last] {
		t.Errorf("the dropped line at %d, told after the last block's row at %d", got, at[last])
	}
	if got := len(at); got != 2*blocks {
		t.Errorf("%d lines told, want %d", got, 2*blocks)
	}
}
