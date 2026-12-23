package app_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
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
	// A draft that changes a step, so that both children run.
	r.draftOps(`[{"op":"set","path":["Steps",1,"Filter","Builtin","MinTextLength"],"value":2}]`)
	r.e.host.SetPreviewTimes(20*time.Millisecond, time.Millisecond)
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

	// Run the preview over the same lines.
	r.draftOps(`[{"op":"set","path":["Steps",1,"Filter","Builtin","MinTextLength"],"value":4}]`)
	waitFor(t, "the preview", func() bool {
		data, _ := json.Marshal(r.e.host.Status().Preview)
		return strings.Contains(string(data), `"state":"done"`)
	})
	if got := r.e.host.PreviewChildren(); got == 0 {
		t.Error("the preview started no helper")
	}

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
	text := replayConfig + "# ${BAP_TEST_COMMENTED} is read too, as the loader does.\n" +
		"Extra: ${BAP_TEST_DEFAULTED:-x} and ${BAP_TEST_NAMED}\n"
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

	// And what the Host really starts the helper with.
	r := newReplayEnv(t, text, replayLines())
	var env []string
	r.e.host.OnChildStart(func(cmd *exec.Cmd) { env = cmd.Env }, nil)
	r.replay(`{"range":"all"}`)
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if !slices.ContainsFunc(allowed, func(a string) bool { return strings.EqualFold(a, name) }) {
			t.Errorf("the helper was started with %s", name)
		}
	}
	if len(env) < 2 {
		t.Errorf("the helper's environment: %v", env)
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

// The helper ends when nobody reads what it writes: a host that died.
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
	header, _ := json.Marshal(map[string]any{"config": []byte(replayConfig), "dir": ".", "mode": "replay", "stepIds": []string{"s1", "s2", "s3"}, "lines": 100000})
	w := bufio.NewWriter(stdin)
	_, _ = w.Write(append(header, '\n'))
	_ = w.Flush()
	// The reader goes, and so does the writer: the helper has nobody left.
	_ = stdout.Close()
	_ = stdin.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("the helper ended well with its input cut")
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the helper outlived its parent's pipes")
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
