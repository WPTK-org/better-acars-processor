package app_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	const zone = `[{"op":"set","path":["ACARSProcessorSettings","Timezone"],"value":"${BAP_TEST_ZONE}"}]`
	withZone := strings.Replace(applyConfig, "LogLevel: warn # kept", "LogLevel: warn\n  Timezone: ${BAP_TEST_ZONE}", 1)

	t.Run("apply", func(t *testing.T) {
		a := newApplyEnv(t, applyConfig)
		a.ok(zone)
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
		useProgramGlobals(t)
		dir := t.TempDir()
		brokenDBConfig(t, dir)
		named := filepath.Join(dir, "Canary-broken.db")
		if err := os.Rename(filepath.Join(dir, "broken.db"), named); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BAP_TEST_DB", filepath.ToSlash(named))
		a := startApply(t, dir, applyConfig)
		a.ok(`[{"op":"set","path":["ACARSProcessorSettings","Database"],"value":{"Enabled":true,"Type":"sqlite","SQLiteDatabasePath":"${BAP_TEST_DB}"}}]`)
		wantStatus(t, a.apply(""), http.StatusAccepted)
		job := a.job()
		if job["state"] != "failed" || job["stage"] != float64(4) || len(job["lines"].([]any)) == 0 {
			t.Fatalf("job = %v", job)
		}
		a.noCanary("start", job)
	})
}

// A send that is queued after the job was accepted, and before the Run stops, is
// not dropped without a word: with no leave to drop, the job fails and the Run
// goes on; with it, the send is dropped and the queue is empty.
func TestApplyWaitingQueuedAfterAcceptance(t *testing.T) {
	f := testutil.NewFakeServer(t)
	text := "ACARSProcessorSettings: {LogLevel: warn}\nSteps:\n  - Send: {Webhook: {URL: " + f.URL + ", Method: POST, PayloadGoTemplate: x, Delay: 1h}}\n"
	for _, drop := range []bool{false, true} {
		name := "refused"
		if drop {
			name = "dropped"
		}
		t.Run(name, func(t *testing.T) {
			a := newApplyEnv(t, text)
			a.ok(setDebug)
			run := a.runID()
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
			extra := ""
			if drop {
				extra = `,"dropWaiting":true`
			}
			wantStatus(t, a.apply(extra), http.StatusAccepted)
			job := a.job()
			if drop {
				if job["state"] != "done" || a.e.host.Status().Counts.WaitingDelayed != 0 {
					t.Fatalf("job = %v, waiting %d", job, a.e.host.Status().Counts.WaitingDelayed)
				}
				return
			}
			if job["state"] != "failed" || job["stage"] != float64(4) || !strings.Contains(strings.Join(toStrings(job["lines"].([]any)), "\n"), "waiting out a send delay") {
				t.Fatalf("job = %v", job)
			}
			if a.runID() != run || a.e.host.Status().Counts.WaitingDelayed != 1 {
				t.Errorf("the run was restarted: run %d, waiting %d", a.runID(), a.e.host.Status().Counts.WaitingDelayed)
			}
		})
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
	restore := app.SetWriteAtomic(func(string, []byte) error { panic("a made-up failure") })
	wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
	job := a.job()
	restore()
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
	err := a.e.host.Restart(done, nil, []byte(applyConfig), a.e.dir, a.path)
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
	release := app.HoldConfigFiles()
	wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
	time.Sleep(200 * time.Millisecond)
	// Not the status: it reads the files too, and waits behind the job.
	if job := a.e.host.JobNow(); job == nil || job.Stage != 2 || job.State != "running" {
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
	}{
		{"a single file mounted", &os.LinkError{Op: "rename", Old: "a", New: "b", Err: syscall.EBUSY}, "mount the folder"},
		{"another filesystem", &os.LinkError{Op: "rename", Old: "a", New: "b", Err: syscall.EXDEV}, "mount the folder"},
		{"a read-only folder", &os.PathError{Op: "rename", Path: "a", Err: syscall.EROFS}, "read-only"},
		{"no right to write", &os.PathError{Op: "rename", Path: "a", Err: os.ErrPermission}, "cannot be written"},
		{"a symbolic link", errors.Join(errors.New("x"), core.ErrSymbolicLink), "symbolic link"},
		{"another program", errors.New("The process cannot access the file because it is being used by another process."), "another program has it open"},
	} {
		for _, kind := range []string{"apply", "restore"} {
			t.Run(tc.name+" "+kind, func(t *testing.T) {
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
				if job["state"] != "failed" || job["stage"] != float64(3) || !strings.Contains(lines, tc.want) || !strings.Contains(lines, "nothing was changed") {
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
