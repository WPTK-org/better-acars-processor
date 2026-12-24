package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// applyEnv is a Host that has really started a run on a config file in a folder
// of its own, so that Apply stops it and starts another.
type applyEnv struct {
	*draftEnv
	path string
}

func newApplyEnv(t *testing.T, text string) *applyEnv {
	t.Helper()
	useProgramGlobals(t)
	return startApply(t, t.TempDir(), text)
}

// startApply starts a run of text, which is the config file in dir.
func startApply(t *testing.T, dir, text string) *applyEnv {
	t.Helper()
	e := openAuthEnv(t, dir)
	d := &draftEnv{t: t, e: e, cookie: e.setUp(), running: text}
	useConfigFile(t, e, text)
	if err := e.host.Start(context.Background(), []byte(text), dir, core.ConfigFilePath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.host.Stop)
	return &applyEnv{draftEnv: d, path: core.ConfigFilePath}
}

func (a *applyEnv) post(path, body string) *httptest.ResponseRecorder {
	a.t.Helper()
	return a.do("POST", path, body)
}

// apply posts an Apply of the current draft.
func (a *applyEnv) apply(extra string) *httptest.ResponseRecorder {
	a.t.Helper()
	return a.post("/api/apply", `{"rev":"`+a.rev()+`"`+extra+`}`)
}

// job waits for the job to end and returns it as the status shows it.
func (a *applyEnv) job() map[string]any {
	a.t.Helper()
	var job map[string]any
	waitFor(a.t, "the job to end", func() bool {
		data, _ := json.Marshal(a.e.host.Status().Apply)
		job = nil
		_ = json.Unmarshal(data, &job)
		return job != nil && job["state"] != "running"
	})
	// What the Host runs is the file as the job left it, once it has started it.
	if job["state"] == "done" || job["state"] == "failed" && job["stage"] == float64(4) {
		data, _ := os.ReadFile(a.path) // none after a Reload without one
		a.running = string(data)
	}
	return job
}

func (a *applyEnv) runID() int { return a.e.host.Status().Run.ID }

func (a *applyEnv) config() string {
	data, err := os.ReadFile(a.path)
	if err != nil {
		a.t.Fatal(err)
	}
	return string(data)
}

// previous is config.previous.yaml, and whether there is one.
func (a *applyEnv) previous() (string, bool) {
	data, err := os.ReadFile(filepath.Join(a.e.dir, "config.previous.yaml"))
	if os.IsNotExist(err) {
		return "", false
	}
	if err != nil {
		a.t.Fatal(err)
	}
	return string(data), true
}

func (a *applyEnv) healthy() bool { return a.health() == http.StatusOK }

func (a *applyEnv) health() int {
	w := a.e.do("GET", "/healthz", nil, from(localClient))
	return w.Code
}

const applyConfig = `# A made-up config.
ACARSProcessorSettings:
  LogLevel: warn # kept

Steps:
  - Filter:
      Builtin:
        StationID: TEST-1
`

const setDebug = `[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"debug"}]`

// A draft that fails the check is refused at the first stage with the lines the
// check gives, and nothing is written or restarted.
func TestApplyCheckFailedTouchesNothing(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	draft := a.ok(`[{"op":"set","path":["ACARSProcessorSettings","Timezone"],"value":"Nowhere/Land"}]`)
	if draft["check"].(map[string]any)["ok"] != false {
		t.Fatalf("the draft passes its check: %v", draft["check"])
	}
	before, run := a.config(), a.runID()
	wantStatus(t, a.apply(""), http.StatusAccepted)
	job := a.job()
	if job["state"] != "checkfailed" || job["stage"] != float64(1) {
		t.Fatalf("job = %v", job)
	}
	// The lines are the ones the draft's check gives.
	want, exit := app.CheckDraftBytes([]byte(a.draftText()), a.e.dir, "config.draft.yaml")
	if got := toStrings(job["lines"].([]any)); exit != 78 || strings.Join(got, "\n") != strings.Join(want, "\n") || !strings.Contains(strings.Join(got, "\n"), "Nowhere/Land") {
		t.Errorf("lines = %v, want %v", got, want)
	}
	if got := a.config(); got != before {
		t.Errorf("config.yaml changed:\n%s", got)
	}
	if _, ok := a.previous(); ok {
		t.Error("config.previous.yaml was written")
	}
	if a.draftText() == "" {
		t.Error("the draft is gone")
	}
	if a.runID() != run || !a.healthy() {
		t.Error("the run was restarted")
	}
}

// Apply keeps what it replaces in config.previous.yaml, puts the draft in its
// place, removes the draft and restarts the run on it.
func TestApplyKeepsPrevious(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	a.ok(`[{"op":"insertStep","index":1,"step":{"Filter":{"Builtin":{"StationID":"TEST-2"}}}}]`)
	drafted := a.draftText()
	run := a.runID()
	w := a.apply("")
	wantStatus(t, w, http.StatusAccepted)
	var answer struct{ Apply map[string]any }
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || answer.Apply["kind"] != "apply" || answer.Apply["state"] != "running" || len(answer.Apply["stages"].([]any)) != 4 || answer.Apply["changes"] == float64(0) {
		t.Fatalf("answer = %s", w.Body)
	}
	job := a.job()
	if job["state"] != "done" || job["stage"] != float64(4) || job["runningSince"] == nil || job["endedAt"] == nil {
		t.Fatalf("job = %v", job)
	}
	if got := a.config(); got != drafted {
		t.Errorf("config.yaml is not the draft:\n%s", got)
	}
	if prev, ok := a.previous(); !ok || prev != applyConfig {
		t.Errorf("config.previous.yaml = %q", prev)
	}
	if a.draftText() != "" {
		t.Error("the draft was kept")
	}
	if a.runID() != run+1 || !a.healthy() {
		t.Errorf("run %d, was %d", a.runID(), run)
	}
	// The run is the new config: it has two steps.
	if steps := a.e.host.Status().Counts.Steps; len(steps) != 2 {
		t.Errorf("steps of the run = %v", steps)
	}
	_, view := getConfig(t, a.e, a.cookie)
	if view["draft"] != nil || len(view["running"].(map[string]any)["steps"].([]any)) != 2 {
		t.Errorf("config view = %v", view)
	}
	if state := a.e.host.Status().Apply.(*app.ApplyJob).State; state != "done" {
		t.Errorf("status apply = %v", state)
	}
}

// With no config.yaml at all, Apply keeps an empty previous file, and Restore
// brings the empty config back.
func TestApplyFirstStartThenRestore(t *testing.T) {
	a := newApplyEnv(t, "")
	if _, err := os.Stat(a.path); !os.IsNotExist(err) {
		t.Fatal("the folder is not empty")
	}
	a.ok(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"warn"}]`)
	drafted := a.draftText()
	wantStatus(t, a.apply(""), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("job = %v", job)
	}
	if a.config() != drafted {
		t.Error("config.yaml is not the draft")
	}
	if prev, ok := a.previous(); !ok || prev != "" {
		t.Errorf("config.previous.yaml = %q, %v", prev, ok)
	}
	wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" || job["kind"] != "restore" {
		t.Fatalf("job = %v", job)
	}
	if a.config() != "" {
		t.Errorf("config.yaml = %q, want the empty config", a.config())
	}
	if prev, _ := a.previous(); prev != drafted {
		t.Errorf("config.previous.yaml = %q", prev)
	}
	if !a.healthy() {
		t.Error("not running after Restore")
	}
}

// A draft that passes the check but whose run cannot start leaves the new
// config in place with no run, and says so at stage 4. Restore brings the old
// run back.
func TestApplyStartFailureThenRestore(t *testing.T) {
	useProgramGlobals(t)
	dir := t.TempDir()
	// A database the program cannot open, made before anything runs.
	brokenDBConfig(t, dir)
	a := startApply(t, dir, applyConfig)
	// The file is there already, so the request carries the password.
	wantStatus(t, a.withPassword(goodPassword, `[{"op":"set","path":["ACARSProcessorSettings","Database"],"value":{"Enabled":true,"Type":"sqlite","SQLiteDatabasePath":"`+filepath.ToSlash(filepath.Join(dir, "broken.db"))+`"}}]`), http.StatusOK)
	drafted := a.draftText()
	wantStatus(t, a.apply(""), http.StatusAccepted)
	job := a.job()
	if job["state"] != "failed" || job["stage"] != float64(4) || len(job["lines"].([]any)) == 0 {
		t.Fatalf("job = %v", job)
	}
	if a.config() != drafted {
		t.Error("the new config is not in place")
	}
	if state, _ := a.e.host.State(); state != app.RunFailed || a.health() != http.StatusServiceUnavailable {
		t.Errorf("state %s, healthz %d", state, a.health())
	}
	wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("restore job = %v", job)
	}
	if a.config() != applyConfig {
		t.Errorf("config.yaml after Restore:\n%s", a.config())
	}
	if prev, _ := a.previous(); prev != drafted {
		t.Error("the failed config is not the previous one")
	}
	if a.health() != http.StatusOK {
		t.Errorf("healthz %d after Restore", a.health())
	}
}

// Restore and the config change places, and a second Restore changes them back.
func TestRestoreSwaps(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	if w := a.post("/api/restore", "{}"); w.Code != http.StatusNotFound || errorCode(t, w) != "no_previous" {
		t.Fatalf("restore without a previous: %d %s", w.Code, w.Body)
	}
	a.ok(setDebug)
	drafted := a.draftText()
	wantStatus(t, a.apply(""), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("job = %v", job)
	}
	// A draft is left alone by Restore.
	a.ok(`[{"op":"set","path":["ACARSProcessorSettings","Timezone"],"value":"UTC"}]`)
	wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("job = %v", job)
	}
	if a.config() != applyConfig {
		t.Errorf("config.yaml = %q", a.config())
	}
	if prev, _ := a.previous(); prev != drafted {
		t.Errorf("previous = %q", prev)
	}
	if a.draftText() == "" {
		t.Error("Restore removed the draft")
	}
	wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("job = %v", job)
	}
	if a.config() != drafted {
		t.Errorf("a second Restore did not undo the first: %q", a.config())
	}
	if prev, _ := a.previous(); prev != applyConfig {
		t.Errorf("previous = %q", prev)
	}
	// A previous file that does not pass the check is not restored.
	if err := os.WriteFile(filepath.Join(a.e.dir, "config.previous.yaml"), []byte("Steps: not a list\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := a.runID()
	wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
	if job := a.job(); job["state"] != "checkfailed" {
		t.Fatalf("job = %v", job)
	}
	if a.config() != drafted || a.runID() != run {
		t.Error("a refused Restore changed something")
	}
}

// A delayed send that is waiting would be lost by the restart, so the job asks
// first; dropWaiting says to go on.
func TestApplyRefusesWhenWaiting(t *testing.T) {
	f := testutil.NewFakeServer(t)
	text := "ACARSProcessorSettings: {LogLevel: warn}\nSteps:\n  - Send: {Webhook: {URL: " + f.URL + ", Method: POST, PayloadGoTemplate: x, Delay: 1h}}\n"
	a := newApplyEnv(t, text)
	sendLine(a)
	a.ok(setDebug)
	drafted := a.draftText()
	if w := a.post("/api/reload", "{}"); w.Code != http.StatusConflict || errorCode(t, w) != "waiting" || jsonBody(t, w)["count"] != float64(1) {
		t.Errorf("reload: %d %s", w.Code, w.Body)
	}
	w := a.apply("")
	if w.Code != http.StatusConflict || errorCode(t, w) != "waiting" || jsonBody(t, w)["count"] != float64(1) {
		t.Fatalf("apply: %d %s", w.Code, w.Body)
	}
	if a.config() != text || a.draftText() != drafted {
		t.Error("a refused Apply changed a file")
	}
	wantStatus(t, a.apply(`,"dropWaiting":true`), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" || fmt.Sprint(job["lines"]) != "[1 waiting send was dropped.]" {
		t.Fatalf("job = %v", job)
	}
	if n := a.e.host.Status().Counts.WaitingDelayed; n != 0 {
		t.Errorf("%d sends are still waiting after the restart that dropped them", n)
	}
}

// sendLine puts a made-up message into the run.
func sendLine(a *applyEnv) {
	a.t.Helper()
	q := a.e.host.Run().Queue
	app.Ingest("test", "", []byte(strings.TrimSpace(line(madeUpACARS, "MADE UP"))), q, q.Add)
	waitFor(a.t, "a delayed send to wait", func() bool { return a.e.host.Status().Counts.WaitingDelayed == 1 })
}

const secretConfig = `ACARSProcessorSettings:
  LogLevel: warn
Steps:
  - Send:
      Webhook:
        URL: http://example.invalid/hook
        Headers:
          - Name: X-Key
            Value: made-up-secret-value
`

// A config.yaml that was changed by hand is not replaced without asking, and
// what is shown of the change holds no secret. Reload takes the edit up;
// overwrite replaces it.
func TestApplyFileChanged(t *testing.T) {
	a := newApplyEnv(t, secretConfig)
	a.ok(setDebug)
	drafted := a.draftText()
	edited := strings.Replace(strings.Replace(secretConfig, "LogLevel: warn", "LogLevel: error", 1), "made-up-secret-value", "made-up-other-secret", 1) + "# a hand edit\n"
	if err := os.WriteFile(a.path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if !a.e.host.Status().Files.ChangedOnDisk {
		t.Fatal("the status does not say the file changed")
	}
	w := a.apply("")
	if w.Code != http.StatusConflict || errorCode(t, w) != "file_changed" {
		t.Fatalf("apply: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "made-up-secret-value") || strings.Contains(w.Body.String(), "made-up-other-secret") {
		t.Errorf("a secret is in the answer: %s", w.Body)
	}
	diff := jsonBody(t, w)["diff"].([]any)
	if !strings.Contains(strings.Join(toStrings(diff), "\n"), "+ ") || !strings.Contains(strings.Join(toStrings(diff), "\n"), "error") {
		t.Errorf("diff = %v", diff)
	}
	if a.config() != edited || a.draftText() != drafted {
		t.Error("a refused Apply changed a file")
	}
	// Overwrite: the draft is applied, and the hand-edited file is what is kept.
	wantStatus(t, a.apply(`,"overwrite":true`), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("job = %v", job)
	}
	if prev, _ := a.previous(); prev != edited {
		t.Errorf("previous = %q, want the hand-edited file", prev)
	}
	if a.config() != drafted {
		t.Error("config.yaml is not the draft")
	}
}

// Reload checks the file on disk and starts it, and writes nothing.
func TestReload(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	a.ok(setDebug)
	drafted := a.draftText()
	edited := applyConfig + "  - Filter:\n      Builtin:\n        StationID: TEST-3\n"
	if err := os.WriteFile(a.path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	run := a.runID()
	wantStatus(t, a.post("/api/reload", "{}"), http.StatusAccepted)
	job := a.job()
	if job["state"] != "done" || job["kind"] != "reload" || job["stage"] != float64(4) {
		t.Fatalf("job = %v", job)
	}
	if a.runID() != run+1 || len(a.e.host.Status().Counts.Steps) != 2 {
		t.Errorf("run %d, steps %v", a.runID(), a.e.host.Status().Counts.Steps)
	}
	if a.config() != edited {
		t.Error("Reload wrote config.yaml")
	}
	if _, ok := a.previous(); ok {
		t.Error("Reload wrote config.previous.yaml")
	}
	if a.e.host.Status().Files.ChangedOnDisk {
		t.Error("the file still differs from what runs")
	}
	if a.draftText() != drafted {
		t.Error("Reload changed the draft")
	}
	// A file that does not pass the check is not started, and the run goes on.
	if err := os.WriteFile(a.path, []byte("Steps: not a list\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run = a.runID()
	wantStatus(t, a.post("/api/reload", "{}"), http.StatusAccepted)
	if job := a.job(); job["state"] != "checkfailed" || len(job["lines"].([]any)) == 0 {
		t.Fatalf("job = %v", job)
	}
	if a.runID() != run || !a.healthy() {
		t.Error("a refused Reload restarted the run")
	}
}

// A message that was held because its send failed is sent again by the run
// that Apply starts.
func TestApplyResendsHeld(t *testing.T) {
	delays := core.RetryDelays
	t.Cleanup(func() { core.RetryDelays = delays })
	core.RetryDelays = [3]time.Duration{}
	var failing atomic.Bool
	failing.Store(true)
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		if failing.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}
	useProgramGlobals(t)
	dir := t.TempDir()
	text := "ACARSProcessorSettings: {LogLevel: warn, Database: {Enabled: true, Type: sqlite, SQLiteDatabasePath: " + filepath.ToSlash(filepath.Join(dir, "messages.db")) + "}}\nSteps:\n  - Send: {Webhook: {URL: " + f.URL + ", Method: POST, PayloadGoTemplate: made-up-payload}}\n"
	a := startApply(t, dir, text)
	q := a.e.host.Run().Queue
	app.Ingest("test", "", []byte(strings.TrimSpace(line(madeUpACARS, "MADE UP"))), q, q.Add)
	waitFor(t, "the send to be held", func() bool { return a.e.host.Status().Counts.Steps["s1"]["held"] == 1 })
	failing.Store(false)
	before := len(f.All())
	a.ok(setDebug)
	wantStatus(t, a.apply(""), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("job = %v", job)
	}
	waitFor(t, "the held message to be sent again", func() bool {
		all := f.All()
		return len(all) > before && strings.Contains(all[len(all)-1].Body, "made-up-payload")
	})
	waitFor(t, "the message to be counted as sent", func() bool { return a.e.host.Status().Counts.Steps["s1"]["sent"] == 1 })
}

// While a job runs a draft cannot be changed or thrown away, and the job is the
// only one.
func TestOpsRefusedWhileApplying(t *testing.T) {
	f := testutil.NewFakeServer(t)
	text := "ACARSProcessorSettings: {LogLevel: warn}\nSteps:\n  - Send: {Webhook: {URL: " + f.URL + ", Method: POST, PayloadGoTemplate: x}}\n"
	a := newApplyEnv(t, text)
	a.ok(setDebug)
	// Hold the job in its restart: the run is stopped, and Stop waits for a send
	// that is blocked.
	release := make(chan struct{})
	f.Respond = func(http.ResponseWriter, *http.Request) { <-release }
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	q := a.e.host.Run().Queue
	app.Ingest("test", "", []byte(strings.TrimSpace(line(madeUpACARS, "MADE UP"))), q, q.Add)
	waitFor(t, "the send to start", func() bool { return len(f.All()) == 1 })
	rev := a.rev()
	wantStatus(t, a.apply(""), http.StatusAccepted)
	waitFor(t, "stage 4", func() bool {
		job, _ := a.e.host.Status().Apply.(*app.ApplyJob)
		return job != nil && job.Stage == 4
	})
	for name, w := range map[string]*httptest.ResponseRecorder{
		"ops":     a.opsAt(rev, setDebug),
		"delete":  a.do("DELETE", "/api/draft", "", withHeader("If-Match", rev)),
		"apply":   a.post("/api/apply", `{"rev":"`+rev+`"}`),
		"restore": a.post("/api/restore", "{}"),
		"reload":  a.post("/api/reload", "{}"),
	} {
		if w.Code != http.StatusConflict || errorCode(t, w) != "busy" {
			t.Errorf("%s while applying: %d %s", name, w.Code, w.Body)
		}
	}
	// The draft was taken at stage 3, so there is nothing left to check.
	wantStatus(t, a.do("POST", "/api/draft/check", "{}"), http.StatusNotFound)
	close(release)
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("job = %v", job)
	}
	a.ok(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"info"}]`)
}

// Every stage is announced on the event stream, in order, with the state at the end.
func TestApplyStagesEmitted(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	a.ok(setDebug)
	var stages []int
	events := a.e.host.ApplyEvents(t)
	wantStatus(t, a.apply(""), http.StatusAccepted)
	a.job()
	// The job reads as ended just before its last event goes out, and the
	// collector reads the stream on its own goroutine: wait for that event.
	waitFor(t, "the last apply event", func() bool {
		got := events()
		return len(got) > 0 && got[len(got)-1].State != "running"
	})
	last := 0
	for _, job := range events() {
		if job.Stage != last {
			stages = append(stages, job.Stage)
			last = job.Stage
		}
	}
	if got := events(); len(stages) != 4 || stages[0] != 1 || stages[3] != 4 || got[len(got)-1].State != "done" || got[len(got)-1].EndedAt == nil {
		t.Errorf("stages %v, events %+v", stages, got)
	}
	for _, job := range events() {
		if job.Kind != "apply" || len(job.Stages) != 4 {
			t.Errorf("event %+v", job)
		}
	}
}

// A file that cannot be written at stage 2 or 3 leaves the files and the run as
// they were, config.previous.yaml included.
func TestApplyWriteFailuresLeaveFiles(t *testing.T) {
	older := "# an older config\nSteps: []\n"
	for _, tc := range []struct {
		name, failOn string
		stage        float64
		kind         string
	}{
		{"apply, previous", "config.previous.yaml", 2, "apply"},
		{"apply, config", "config.yaml", 3, "apply"},
		{"restore, previous", "config.previous.yaml", 2, "restore"},
		{"restore, config", "config.yaml", 3, "restore"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newApplyEnv(t, applyConfig)
			previous := filepath.Join(a.e.dir, "config.previous.yaml")
			if err := os.WriteFile(previous, []byte(older), 0o600); err != nil {
				t.Fatal(err)
			}
			a.ok(setDebug)
			drafted := a.draftText()
			run := a.runID()
			t.Cleanup(app.SetWriteAtomic(func(path string, data []byte) error {
				if filepath.Base(path) == tc.failOn {
					return &os.PathError{Op: "rename", Path: path, Err: os.ErrPermission}
				}
				return core.WriteAtomic(path, data)
			}))
			if tc.kind == "apply" {
				wantStatus(t, a.apply(""), http.StatusAccepted)
			} else {
				wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
			}
			job := a.job()
			if job["state"] != "failed" || job["stage"] != tc.stage {
				t.Fatalf("job = %v", job)
			}
			if strings.Contains(strings.Join(toStrings(job["lines"].([]any)), "\n"), a.e.dir) {
				t.Errorf("a line names the folder: %v", job["lines"])
			}
			if a.config() != applyConfig {
				t.Errorf("config.yaml changed:\n%s", a.config())
			}
			if prev, _ := a.previous(); prev != older {
				t.Errorf("config.previous.yaml = %q", prev)
			}
			if a.draftText() != drafted {
				t.Error("the draft changed")
			}
			if a.runID() != run || !a.healthy() {
				t.Error("the run was restarted")
			}
		})
	}
}

// With -i the run cannot be restarted, so every job is refused, Reload too.
func TestJobsRefusedInInteractiveMode(t *testing.T) {
	dir := t.TempDir()
	host := app.NewHost(app.HostOptions{ConfigDir: dir, Interactive: true})
	e := &authEnv{t: t, dir: dir, host: host, h: host.Handler(), a: host.Auth()}
	e.a.SetIterations(1000)
	e.a.SetMinFailure(0)
	d := &draftEnv{t: t, e: e, cookie: e.setUp()}
	useConfigFile(t, e, applyConfig)
	for _, path := range []string{"/api/apply", "/api/restore", "/api/reload"} {
		body := "{}"
		if path == "/api/apply" {
			body = `{"rev":"x"}`
		}
		w := d.do("POST", path, body)
		if w.Code != http.StatusConflict || errorCode(t, w) != "readonly" || jsonBody(t, w)["reason"] != "reading standard input" {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}
