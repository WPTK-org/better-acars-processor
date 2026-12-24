package app_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// noCanary fails when the status, which every job's lines reach, or the job
// itself holds the made-up value of an environment variable.
func (a *applyEnv) noCanary(what string, job map[string]any) {
	a.t.Helper()
	all := strings.Join(toStrings(job["lines"].([]any)), "\n")
	if strings.Contains(all, "Canary") {
		a.t.Errorf("%s: the job lines hold the value:\n%s", what, all)
	}
	body := a.e.do("GET", "/api/status", nil, withCookie(a.cookie), from(localClient)).Body.String()
	if strings.Contains(body, "Canary") {
		a.t.Errorf("%s: /api/status holds the value: %s", what, body)
	}
}

// The lines of a job that fails hold no value of the environment, as the lines of
// the draft's check do not: a check that fails (Apply, Restore, Reload) and a
// start that fails.
func TestJobLinesHideEnvironmentValues(t *testing.T) {
	t.Setenv("BAP_TEST_ZONE", "Canary/From-The-Environment")
	withZone := strings.Replace(applyConfig, "LogLevel: warn # kept", "LogLevel: warn\n  Timezone: ${BAP_TEST_ZONE}", 1)

	t.Run("apply", func(t *testing.T) {
		a := newApplyEnv(t, applyConfig)
		// A session cannot write a reference; a draft file put there by hand can hold one.
		putText(t, a.file(), withZone)
		wantStatus(t, a.apply(""), http.StatusAccepted)
		job := a.job()
		if job["state"] != "checkfailed" {
			t.Fatalf("job = %v", job)
		}
		if all := strings.Join(toStrings(job["lines"].([]any)), "\n"); !strings.Contains(all, "BAP_TEST_ZONE") && !strings.Contains(all, "environment") {
			t.Errorf("the lines say nothing of where the value came from:\n%s", all)
		}
		a.noCanary("apply", job)
	})
	t.Run("restore", func(t *testing.T) {
		a := newApplyEnv(t, applyConfig)
		if err := os.WriteFile(filepath.Join(a.e.dir, "config.previous.yaml"), []byte(withZone), 0o600); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
		job := a.job()
		if job["state"] != "checkfailed" {
			t.Fatalf("job = %v", job)
		}
		a.noCanary("restore", job)
	})
	t.Run("reload", func(t *testing.T) {
		a := newApplyEnv(t, applyConfig)
		if err := os.WriteFile(a.path, []byte(withZone), 0o600); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, a.post("/api/reload", "{}"), http.StatusAccepted)
		job := a.job()
		if job["state"] != "checkfailed" {
			t.Fatalf("job = %v", job)
		}
		a.noCanary("reload", job)
	})
	t.Run("start", func(t *testing.T) {
		// A start that fails with a message that holds the whole value: the
		// database is said to be a folder.
		useProgramGlobals(t)
		dir := t.TempDir()
		folder := filepath.Join(dir, "Canary-a-folder.db")
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BAP_TEST_DB", filepath.ToSlash(folder))
		logs := testutil.CaptureLogs(t)
		a := startApply(t, dir, applyConfig)
		putText(t, a.file(), strings.Replace(applyConfig, "LogLevel: warn # kept", "LogLevel: warn\n  Database: {Enabled: true, Type: sqlite, SQLiteDatabasePath: \"${BAP_TEST_DB}\"}", 1))
		wantStatus(t, a.apply(""), http.StatusAccepted)
		job := a.job()
		if job["state"] != "failed" || job["stage"] != float64(4) || len(job["lines"].([]any)) == 0 {
			t.Fatalf("job = %v", job)
		}
		// The error itself holds the value, so the checks below can fail.
		if !strings.Contains(logs.String(), "Canary-a-folder.db") {
			t.Fatalf("the start failure does not hold the value, so this test shows nothing:\n%s", logs)
		}
		if all := strings.Join(toStrings(job["lines"].([]any)), "\n"); !strings.Contains(all, "BAP_TEST_DB") {
			t.Errorf("the lines do not name the variable that stands in for the value:\n%s", all)
		}
		a.noCanary("start", job)
	})
	// A value that is part of a longer one does not leave the rest showing.
	t.Run("longest first", func(t *testing.T) {
		t.Setenv("BAP_TEST_SHORT", "Canary-part")
		t.Setenv("BAP_TEST_LONG", "Canary-part-and-the-rest")
		got := app.HideEnvironment([]byte("a: ${BAP_TEST_SHORT}\nb: ${BAP_TEST_LONG}\n"), []string{"error: Canary-part-and-the-rest is wrong"})
		if len(got) != 1 || got[0] != "error: ${BAP_TEST_LONG} is wrong" {
			t.Errorf("lines = %q", got)
		}
	})
}

// A send that is queued after the job was accepted, and before the Run stops, is
// dropped like everything in flight at a restart: the count at acceptance was the
// consent, so the job does not fail, the new config runs, and the job's lines say
// how many were really dropped.
func TestApplyWaitingQueuedAfterAcceptance(t *testing.T) {
	f := testutil.NewFakeServer(t)
	text := "ACARSProcessorSettings: {LogLevel: warn}\nSteps:\n  - Send: {Webhook: {URL: " + f.URL + ", Method: POST, PayloadGoTemplate: x, Delay: 1h}}\n"
	a := newApplyEnv(t, text)
	a.ok(setDebug)
	run := a.runID()
	drafted := a.draftText()
	// The send arrives while the files are written.
	var once sync.Once
	t.Cleanup(app.SetWriteAtomic(func(path string, data []byte) error {
		once.Do(func() {
			q := a.e.host.Run().Queue
			app.Ingest("test", "", []byte(strings.TrimSpace(line(madeUpACARS, "MADE UP"))), q, q.Add)
			deadline := time.Now().Add(5 * time.Second)
			// Not through the status: the files are locked while this runs.
			for q.State.WaitingDelayed() != 1 && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
		})
		return core.WriteAtomic(path, data)
	}))
	wantStatus(t, a.apply(""), http.StatusAccepted)
	job := a.job()
	if job["state"] != "done" || strings.Join(toStrings(job["lines"].([]any)), "\n") != "1 waiting send was dropped." {
		t.Fatalf("job = %v", job)
	}
	if a.config() != drafted || a.runID() == run || a.e.host.Status().Counts.WaitingDelayed != 0 {
		t.Errorf("the new config does not run: run %d, waiting %d", a.runID(), a.e.host.Status().Counts.WaitingDelayed)
	}
}

// Restore and Reload may be posted with no body, as the contract says.
func TestRestoreAndReloadWithoutBody(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	if err := os.WriteFile(filepath.Join(a.e.dir, "config.previous.yaml"), []byte("Steps: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, a.post("/api/reload", ""), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("reload job = %v", job)
	}
	wantStatus(t, a.post("/api/restore", ""), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("restore job = %v", job)
	}
	// A body that is not JSON is still refused.
	if w := a.post("/api/reload", "{"); w.Code != http.StatusBadRequest {
		t.Errorf("a broken body: %d %s", w.Code, w.Body)
	}
}

// A hand edit of nothing but a secret is a change the diff says is there, and a
// file that cannot be read is not shown as an empty one.
func TestApplyFileChangedOnlyHiddenAndUnreadable(t *testing.T) {
	a := newApplyEnv(t, secretConfig)
	a.ok(setDebug)
	edited := strings.Replace(secretConfig, "made-up-secret-value", "made-up-other-secret", 1)
	if err := os.WriteFile(a.path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	w := a.apply("")
	if w.Code != http.StatusConflict || errorCode(t, w) != "file_changed" {
		t.Fatalf("apply: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "made-up-") && strings.Contains(w.Body.String(), "secret") {
		t.Errorf("a secret is in the answer: %s", w.Body)
	}
	diff, ok := jsonBody(t, w)["diff"].([]any)
	if !ok || len(diff) == 0 {
		t.Fatalf("diff = %v in %s", jsonBody(t, w)["diff"], w.Body)
	}
	if got := strings.Join(toStrings(diff), "\n"); !strings.Contains(got, "only hidden values changed") {
		t.Errorf("diff = %q", got)
	}

	// A file over the limit is not read, and the answer says it cannot be shown.
	big := "# " + strings.Repeat("a made-up line of a made-up config\n# ", 130000)
	if err := os.WriteFile(a.path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	w = a.apply("")
	diff = jsonBody(t, w)["diff"].([]any)
	if got := strings.Join(toStrings(diff), "\n"); !strings.Contains(got, "+ (this text cannot be shown)") || strings.Contains(got, "made-up line") {
		t.Errorf("diff = %.200q", got)
	}
}

// A job that panics is a failed job, not one that stays busy for good.
func TestJobPanicEndsTheJob(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	if err := os.WriteFile(filepath.Join(a.e.dir, "config.previous.yaml"), []byte("Steps: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	job := func() map[string]any {
		defer app.SetWriteAtomic(func(string, []byte) error { panic("a made-up failure") })()
		wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
		return a.job()
	}()
	if job["state"] != "failed" || job["endedAt"] == nil {
		t.Fatalf("job = %v", job)
	}
	wantStatus(t, a.post("/api/reload", "{}"), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" {
		t.Errorf("the next job = %v", job)
	}
}

// Close waits for the job, which then starts no Run, though the Host never had
// one: its context is the Host's own.
func TestCloseEndsAJobOnAHostWithNoRun(t *testing.T) {
	useProgramGlobals(t)
	dir := t.TempDir()
	e := openAuthEnv(t, dir)
	d := &draftEnv{t: t, e: e, cookie: e.setUp()}
	useConfigFile(t, e, "")
	if err := os.WriteFile(filepath.Join(dir, "config.previous.yaml"), []byte(applyConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	restore := app.SetWriteAtomic(func(path string, data []byte) error {
		once.Do(func() { close(entered) })
		<-release
		return core.WriteAtomic(path, data)
	})
	defer restore()
	wantStatus(t, d.do("POST", "/api/restore", "{}"), http.StatusAccepted)
	<-entered
	closed := make(chan struct{})
	go func() {
		e.host.Close()
		close(closed)
	}()
	<-e.host.LifeDone()
	select {
	case <-closed:
		t.Fatal("Close returned while the job runs")
	case <-time.After(100 * time.Millisecond):
	}
	// A job is not accepted any more.
	if w := d.do("POST", "/api/reload", "{}"); w.Code != http.StatusConflict {
		t.Errorf("a job while closing: %d %s", w.Code, w.Body)
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return after the job ended")
	}
	job, _ := e.host.Status().Apply.(*app.ApplyJob)
	if job == nil || job.State != "failed" || len(job.Lines) != 1 || job.Lines[0] != "the program is stopping" || job.EndedAt == nil {
		t.Fatalf("job = %+v", job)
	}
	if e.host.Run() != nil {
		t.Error("a Run was started after the Host was closed")
	}
}

// A Start or a Restart for a program that is stopping builds no Run and stops
// none.
func TestStartRefusesAProgramThatIsStopping(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	run := a.runID()
	done, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := a.e.host.Restart(done, []byte(applyConfig), a.e.dir, a.path)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Restart = %v", err)
	}
	if a.e.host.Run() == nil || a.runID() != run || !a.healthy() {
		t.Error("the Run that was up was stopped")
	}
	a.e.host.Stop()
	if err := a.e.host.Start(done, []byte(applyConfig), a.e.dir, a.path); !errors.Is(err, context.Canceled) {
		t.Fatalf("Start = %v", err)
	}
	if a.e.host.Run() != nil || a.runID() != run {
		t.Error("a Run was built for a program that is stopping")
	}
}

// The files of the config are not replaced while the status reads them: a job
// waits for the reader.
func TestJobWaitsForReadersOfTheFiles(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	if err := os.WriteFile(filepath.Join(a.e.dir, "config.previous.yaml"), []byte("Steps: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(app.HoldConfigFiles())
	defer release()
	wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
	// Not the status: it reads the files too, and waits behind the job.
	waitFor(t, "the job to reach the files", func() bool {
		job := a.e.host.JobNow()
		return job != nil && job.Stage >= 2
	})
	time.Sleep(200 * time.Millisecond) // time in which it must not get further
	if job := a.e.host.JobNow(); job.Stage != 2 || job.State != "running" {
		t.Errorf("job = %+v", job)
	}
	release()
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("job = %v", job)
	}
}

// Reading the status while jobs replace the files always answers.
func TestStatusAnswersWhileFilesAreReplaced(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	if err := os.WriteFile(filepath.Join(a.e.dir, "config.previous.yaml"), []byte(applyConfig+"# the other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 4 {
			w := a.post("/api/restore", "{}")
			if w.Code != http.StatusAccepted {
				a.t.Errorf("restore: %d %s", w.Code, w.Body)
				break
			}
			for deadline := time.Now().Add(10 * time.Second); a.e.host.JobBusy() && time.Now().Before(deadline); {
				time.Sleep(5 * time.Millisecond)
			}
		}
		close(stop)
	}()
	for reads := 0; ; reads++ {
		if w := a.e.do("GET", "/api/status", nil, withCookie(a.cookie), from(localClient)); w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
		select {
		case <-stop:
			wg.Wait()
			if reads == 0 {
				t.Error("no read was made")
			}
			if job := a.e.host.Status().Apply; job == nil {
				t.Error("no job ran")
			}
			return
		default:
		}
	}
}

// What went wrong when config.yaml cannot be put in place is told in words that
// say what to do, and the files and the Run are as they were.
func TestConfigReplaceFailureWords(t *testing.T) {
	older := "# an older config\nSteps: []\n"
	for _, tc := range []struct {
		name string
		err  error
		want string
		not  string
	}{
		{"a single file mounted", &os.LinkError{Op: "rename", Old: "a", New: "b", Err: syscall.EBUSY}, "mount the folder", ""},
		{"another filesystem", &os.LinkError{Op: "rename", Old: "a", New: "b", Err: syscall.EXDEV}, "mount the folder", ""},
		{"a read-only folder", &os.PathError{Op: "rename", Path: "a", Err: syscall.EROFS}, "read-only", ""},
		{"no right to write", &os.PathError{Op: "rename", Path: "a", Err: os.ErrPermission}, "cannot be written", ""},
		{"no right to write, off Windows it is never an open file", &os.PathError{Op: "rename", Path: "a", Err: os.ErrPermission}, "", "may be open in another program"},
		{"a symbolic link", errors.Join(errors.New("x"), core.ErrSymbolicLink), "symbolic link", ""},
		{"something else", &os.LinkError{Op: "rename", Old: "a/folder", New: "b/folder", Err: syscall.EIO}, syscall.EIO.Error(), "folder"},
		{"another program", errors.New("The process cannot access the file because it is being used by another process."), "another program has it open", ""},
	} {
		for _, kind := range []string{"apply", "restore"} {
			t.Run(tc.name+" "+kind, func(t *testing.T) {
				// Not Windows, where access denied may mean an open file (below).
				t.Cleanup(app.SetWindows(false))
				// The folder can be written, so only the platform could make this an open file.
				t.Cleanup(app.UseWriteProbe(func(string) error { return nil }))
				a := newApplyEnv(t, applyConfig)
				previous := filepath.Join(a.e.dir, "config.previous.yaml")
				if err := os.WriteFile(previous, []byte(older), 0o600); err != nil {
					t.Fatal(err)
				}
				a.ok(setDebug)
				drafted := a.draftText()
				run := a.runID()
				t.Cleanup(app.SetWriteAtomic(func(path string, data []byte) error {
					if filepath.Base(path) == "config.yaml" {
						return tc.err
					}
					return core.WriteAtomic(path, data)
				}))
				if kind == "apply" {
					wantStatus(t, a.apply(""), http.StatusAccepted)
				} else {
					wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
				}
				job := a.job()
				lines := strings.Join(toStrings(job["lines"].([]any)), "\n")
				if job["state"] != "failed" || job["stage"] != float64(3) || !strings.Contains(lines, tc.want) || (tc.not != "" && strings.Contains(lines, tc.not)) || !strings.Contains(lines, "nothing was changed") {
					t.Fatalf("job = %v", job)
				}
				if strings.Contains(lines, a.e.dir) || a.config() != applyConfig {
					t.Errorf("lines %q, config.yaml:\n%s", lines, a.config())
				}
				if prev, _ := a.previous(); prev != older || a.draftText() != drafted {
					t.Errorf("previous %q, draft changed %t", prev, a.draftText() != drafted)
				}
				if a.runID() != run || !a.healthy() {
					t.Error("the run was restarted")
				}
			})
		}
	}
}

// A config.yaml that is a symbolic link is not written through: the page is told
// so and nothing is touched.
func TestApplyRefusesASymbolicLink(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	a.ok(setDebug)
	target := filepath.Join(a.e.dir, "elsewhere.yaml")
	if err := os.Rename(a.path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, a.path); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	w := a.apply("")
	if w.Code != http.StatusConflict || errorCode(t, w) != "readonly" {
		t.Fatalf("apply: %d %s", w.Code, w.Body)
	}
	if data, _ := os.ReadFile(target); string(data) != applyConfig {
		t.Error("the file behind the link was written")
	}
}

// On Windows, access denied for config.yaml is told apart: when the folder can
// be written, the file is held by another program (an editor, antivirus) and the
// person is told to close it; when it cannot, the folder is the trouble.
func TestConfigReplaceAccessDeniedOnWindows(t *testing.T) {
	denied := &os.PathError{Op: "rename", Path: "a", Err: os.ErrPermission}
	for _, tc := range []struct {
		name  string
		probe error
		want  string
	}{
		{"file held", nil, "config.yaml may be open in another program. Close it there and %s again. Nothing was changed."},
		{"folder not writable", os.ErrPermission, "the folder cannot be written by this program"},
	} {
		for _, kind := range []string{"apply", "restore"} {
			t.Run(tc.name+" "+kind, func(t *testing.T) {
				t.Cleanup(app.SetWindows(true))
				a := newApplyEnv(t, applyConfig)
				if err := os.WriteFile(filepath.Join(a.e.dir, "config.previous.yaml"), []byte("Steps: []\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				a.ok(setDebug)
				// The folder is writable when the job is accepted and found not to be
				// when the replace is refused.
				var refused atomic.Bool
				t.Cleanup(app.UseWriteProbe(func(string) error {
					if refused.Load() {
						return tc.probe
					}
					return nil
				}))
				t.Cleanup(app.SetWriteAtomic(func(path string, data []byte) error {
					if filepath.Base(path) == "config.yaml" {
						refused.Store(true)
						return denied
					}
					return core.WriteAtomic(path, data)
				}))
				if kind == "apply" {
					wantStatus(t, a.apply(""), http.StatusAccepted)
				} else {
					wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
				}
				job := a.job()
				lines := strings.Join(toStrings(job["lines"].([]any)), "\n")
				want := strings.Replace(tc.want, "%s", kind, 1)
				if job["state"] != "failed" || job["stage"] != float64(3) || !strings.Contains(lines, want) || a.config() != applyConfig {
					t.Fatalf("job = %v", job)
				}
			})
		}
	}
}

// A panic inside the locked section of a job ends the job as failed, and the
// draft routes answer afterwards: the locks are released by defer.
func TestApplyPanicReleasesLocks(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	a.ok(setDebug)
	run := a.runID()
	t.Cleanup(app.SetRemoveFile(func(string) error { panic("made-up failure") }))
	wantStatus(t, a.apply(""), http.StatusAccepted)
	if job := a.job(); job["state"] != "failed" {
		t.Fatalf("job = %v", job)
	}
	// It came between the two: the file is the new one, and the run the old one's.
	if a.config() == applyConfig || a.runID() != run {
		t.Errorf("run %d after %d, and the config is\n%s", a.runID(), run, a.config())
	}
	restore := app.SetRemoveFile(func(string) error { return nil })
	defer restore()
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.do("GET", "/api/config", "")
		a.e.host.Status()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a draft read hangs after a panic in the job")
	}
}

// A check line names the file by its name, as the draft's check does, never by
// its path: a session reads the lines of a job, and the path of the config folder
// is a path of the machine.
func TestJobCheckLinesNameNoPath(t *testing.T) {
	const bad = `[{"op":"set","path":["ACARSProcessorSettings","Timezone"],"value":"Nowhere/Made-Up"}]`
	withBad := strings.Replace(applyConfig, "LogLevel: warn # kept", "LogLevel: warn\n  Timezone: Nowhere/Made-Up", 1)
	noPath := func(t *testing.T, a *applyEnv, job map[string]any, file string) {
		t.Helper()
		if job["state"] != "checkfailed" {
			t.Fatalf("job = %v", job)
		}
		all := strings.Join(toStrings(job["lines"].([]any)), "\n")
		if !strings.Contains(all, "Nowhere/Made-Up") && !strings.Contains(all, "Timezone") {
			t.Fatalf("the lines say nothing of the fault, so this test shows nothing:\n%s", all)
		}
		for _, path := range []string{a.e.dir, filepath.ToSlash(a.e.dir)} {
			if strings.Contains(all, path) {
				t.Errorf("a job line holds the path of the config folder:\n%s", all)
			}
		}
		if !strings.Contains(all, file) {
			t.Errorf("the lines do not name %s:\n%s", file, all)
		}
	}
	t.Run("apply", func(t *testing.T) {
		a := newApplyEnv(t, applyConfig)
		a.ok(bad)
		wantStatus(t, a.apply(""), http.StatusAccepted)
		noPath(t, a, a.job(), "config.draft.yaml")
	})
	t.Run("restore", func(t *testing.T) {
		a := newApplyEnv(t, applyConfig)
		if err := os.WriteFile(filepath.Join(a.e.dir, "config.previous.yaml"), []byte(withBad), 0o600); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
		noPath(t, a, a.job(), "config.previous.yaml")
	})
	t.Run("reload", func(t *testing.T) {
		a := newApplyEnv(t, applyConfig)
		if err := os.WriteFile(a.path, []byte(withBad), 0o600); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, a.post("/api/reload", "{}"), http.StatusAccepted)
		noPath(t, a, a.job(), "config.yaml")
	})
	t.Run("reload of a file that cannot be read as a config", func(t *testing.T) {
		a := newApplyEnv(t, applyConfig)
		if err := os.WriteFile(a.path, []byte("Steps: [unclosed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, a.post("/api/reload", "{}"), http.StatusAccepted)
		job := a.job()
		if job["state"] != "checkfailed" {
			t.Fatalf("job = %v", job)
		}
		if all := strings.Join(toStrings(job["lines"].([]any)), "\n"); strings.Contains(all, a.e.dir) || strings.Contains(all, filepath.ToSlash(a.e.dir)) {
			t.Errorf("a job line holds the path of the config folder:\n%s", all)
		}
	})
	t.Run("reload of a config.yaml that is a folder", func(t *testing.T) {
		a := newApplyEnv(t, applyConfig)
		if err := os.Remove(a.path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(a.path, 0o700); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, a.post("/api/reload", "{}"), http.StatusAccepted)
		job := a.job()
		if job["state"] != "checkfailed" {
			t.Fatalf("job = %v", job)
		}
		all := strings.Join(toStrings(job["lines"].([]any)), "\n")
		if !strings.Contains(all, "config.yaml cannot be read") || strings.Contains(all, a.e.dir) || strings.Contains(all, filepath.ToSlash(a.e.dir)) {
			t.Errorf("job lines:\n%s", all)
		}
	})
	t.Run("reload where there never was a config.yaml", func(t *testing.T) {
		a := newApplyEnv(t, "")
		wantStatus(t, a.post("/api/reload", "{}"), http.StatusAccepted)
		job := a.job()
		all := strings.Join(append(toStrings(job["lines"].([]any)), a.e.host.Status().Warnings...), "\n")
		if strings.Contains(all, a.e.dir) || strings.Contains(all, filepath.ToSlash(a.e.dir)) {
			t.Errorf("a line holds the path of the config folder (job %v):\n%s", job["state"], all)
		}
		if !strings.Contains(all, "config.yaml was not found") {
			t.Errorf("no notice that the file was not found (job %v):\n%s", job["state"], all)
		}
	})
}

// A reference that is not quoted in a flow mapping is not YAML until it is
// replaced; the program replaces it first, so a Reload of it goes through.
func TestReloadUnquotedReferenceInFlowMapping(t *testing.T) {
	t.Setenv("BAP_TEST_LEVEL", "warn")
	a := newApplyEnv(t, applyConfig)
	text := strings.Replace(applyConfig, "ACARSProcessorSettings:\n  LogLevel: warn # kept", "ACARSProcessorSettings: {LogLevel: ${BAP_TEST_LEVEL}}", 1)
	if text == applyConfig {
		t.Fatal("the test config was not changed")
	}
	if err := os.WriteFile(a.path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, a.post("/api/reload", "{}"), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("job = %v", job)
	}
}

// putText writes a file of a test by hand.
func putText(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
