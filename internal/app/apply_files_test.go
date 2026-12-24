package app_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// olderConfig is the only copy of a config: the one that config.previous.yaml holds.
const olderConfig = "# an older config\nSteps: []\n"

// withOlder is a program that runs applyConfig, with olderConfig as the one before
// it and a draft that changes a setting.
func withOlder(t *testing.T) *applyEnv {
	t.Helper()
	a := newApplyEnv(t, applyConfig)
	if err := os.WriteFile(filepath.Join(a.e.dir, "config.previous.yaml"), []byte(olderConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	a.ok(setDebug)
	return a
}

// start starts an Apply or a Restore.
func (a *applyEnv) start(kind string) {
	a.t.Helper()
	if kind == "apply" {
		wantStatus(a.t, a.apply(""), http.StatusAccepted)
	} else {
		wantStatus(a.t, a.post("/api/restore", "{}"), http.StatusAccepted)
	}
}

// filesWith are the files of the config folder that hold text.
func (a *applyEnv) filesWith(text string) (names []string) {
	a.t.Helper()
	files, err := os.ReadDir(a.e.dir)
	if err != nil {
		a.t.Fatal(err)
	}
	for _, f := range files {
		if data, err := os.ReadFile(filepath.Join(a.e.dir, f.Name())); err == nil && strings.Contains(string(data), text) {
			names = append(names, f.Name())
		}
	}
	return names
}

// Whenever the program ends during a Restore, the config it was to bring back is
// in a file.
func TestRestoreAlwaysHasTheConfigOnDisk(t *testing.T) {
	a := withOlder(t)
	steps := 0
	t.Cleanup(app.SetFileStep(func(step, path string) error {
		steps++
		if len(a.filesWith("# an older config")) == 0 {
			t.Errorf("before the %s of %s it is in no file", step, filepath.Base(path))
		}
		return nil
	}))
	a.start("restore")
	if job := a.job(); job["state"] != "done" || steps != 4 {
		t.Fatalf("job = %v after %d steps", job, steps)
	}
	if prev, _ := a.previous(); a.config() != olderConfig || prev != applyConfig {
		t.Errorf("config.yaml = %q, config.previous.yaml = %q", a.config(), prev)
	}
}

// A Restore that the end of the program cuts between its two renames, and one that
// is cut while it puts the first back, leave the config that was to come back in a
// hidden file only. The sweep of the next start does not take it.
func TestSweepKeepsTheOnlyCopyOfACutRestore(t *testing.T) {
	// The renames are config.previous.yaml, config.yaml and, when that one failed,
	// config.previous.yaml again.
	for name, cut := range map[string]int{"before the second rename": 2, "while putting the first back": 3} {
		t.Run(name, func(t *testing.T) {
			a := withOlder(t)
			renames := 0
			t.Cleanup(app.SetFileStep(func(step, path string) error {
				if step != "rename" {
					return nil
				}
				if renames++; renames < cut {
					if renames == 2 {
						return &os.PathError{Op: step, Path: path, Err: syscall.EIO}
					}
					return nil
				}
				// Here the program ends. The folder is as its next start finds it, some
				// time later.
				before := a.filesWith("# an older config")
				if len(before) != 1 || !strings.HasSuffix(before[0], ".tmp") {
					t.Errorf("before the sweep it is in %q, not in one hidden file", before)
				}
				old := time.Now().Add(-time.Hour)
				for _, left := range before {
					if err := os.Chtimes(filepath.Join(a.e.dir, left), old, old); err != nil {
						t.Error(err)
					}
				}
				app.SweepLeftovers(a.e.dir, time.Minute)
				// The look at whether the folder can be written sweeps too.
				if reason := app.ConfigBlock(filepath.Join(a.e.dir, "config.yaml")); reason != "" {
					t.Errorf("reason %q", reason)
				}
				if len(a.filesWith("# an older config")) == 0 {
					t.Error("the only copy was swept")
				}
				return nil
			}))
			a.start("restore")
			if job := a.job(); renames != cut {
				t.Errorf("%d renames, want %d: %v", renames, cut, job)
			}
		})
	}
}

// A disk that is full after the first of the two files is written leaves both as
// they were.
func TestDiskFullDuringAJob(t *testing.T) {
	for _, kind := range []string{"apply", "restore"} {
		t.Run(kind, func(t *testing.T) {
			a := withOlder(t)
			full := false
			t.Cleanup(app.SetFileStep(func(step, path string) error {
				if filepath.Base(path) == "config.yaml" {
					full = true
				}
				if full && step == "write" {
					return &os.PathError{Op: "write", Path: path, Err: syscall.ENOSPC}
				}
				return nil
			}))
			a.start(kind)
			job := a.job()
			lines := strings.Join(toStrings(job["lines"].([]any)), "\n")
			if job["state"] != "failed" || !strings.Contains(lines, "nothing was changed") {
				t.Errorf("job = %v", job)
			}
			if prev, _ := a.previous(); a.config() != applyConfig || prev != olderConfig {
				t.Errorf("config.yaml = %q, config.previous.yaml = %q", a.config(), prev)
			}
			if left, _ := filepath.Glob(filepath.Join(a.e.dir, ".*.tmp")); len(left) != 0 {
				t.Errorf("left behind: %q", left)
			}
		})
	}
}

// When config.previous.yaml cannot be put back, the job does not say that nothing
// was changed.
func TestJobSaysPreviousWasNotPutBack(t *testing.T) {
	for _, windows := range []bool{false, true} {
		for _, kind := range []string{"apply", "restore"} {
			t.Run(fmt.Sprintf("windows %t, %s", windows, kind), func(t *testing.T) {
				a := withOlder(t)
				t.Cleanup(app.SetWindows(windows))
				failing := false
				restore := app.SetFileStep(func(step, path string) error {
					if step == "rename" && filepath.Base(path) == "config.yaml" {
						failing = true
					}
					if failing {
						return &os.PathError{Op: step, Path: path, Err: os.ErrPermission}
					}
					return nil
				})
				a.start(kind)
				job := a.job()
				restore()
				lines := strings.ToLower(strings.Join(toStrings(job["lines"].([]any)), "\n"))
				if job["state"] != "failed" || strings.Contains(lines, "nothing was changed") || !strings.Contains(lines, "config.previous.yaml could not be put back") {
					t.Errorf("job = %v", job)
				}
			})
		}
	}
}

// config.yaml was removed by hand while the program runs on it: what runs is what
// Apply and Restore keep as the previous config.
func TestJobWithTheFileGoneKeepsWhatRuns(t *testing.T) {
	for _, kind := range []string{"apply", "restore"} {
		t.Run(kind, func(t *testing.T) {
			a := withOlder(t)
			if err := os.Remove(a.path); err != nil {
				t.Fatal(err)
			}
			a.start(kind)
			if job := a.job(); job["state"] != "done" {
				t.Fatalf("job = %v", job)
			}
			if prev, _ := a.previous(); prev != applyConfig {
				t.Errorf("config.previous.yaml = %q, want what ran", prev)
			}
		})
	}
}

// Reload of a file that is gone is refused and the run goes on.
func TestReloadWithTheFileGone(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	if err := os.Remove(a.path); err != nil {
		t.Fatal(err)
	}
	run := a.runID()
	wantStatus(t, a.post("/api/reload", "{}"), http.StatusAccepted)
	job := a.job()
	if lines := strings.Join(toStrings(job["lines"].([]any)), "\n"); job["state"] != "checkfailed" || !strings.Contains(lines, "config.yaml cannot be read") || strings.Contains(lines, a.e.dir) {
		t.Errorf("job = %v", job)
	}
	if a.runID() != run || !a.healthy() {
		t.Error("the run did not go on")
	}
}

// The log says that a Reload was refused and why, as nobody who sends SIGHUP sees
// the page. No value of the environment is in it.
func TestRefusedReloadIsLogged(t *testing.T) {
	const secret = "made-up-secret-value"
	t.Setenv("MADE_UP_LEVEL", secret)
	for name, c := range map[string]struct{ text, want string }{
		"gone":             {"", "config.yaml cannot be read"},
		"does not check":   {"Steps: 5\n", "Steps"},
		"a value from env": {"ACARSProcessorSettings: {LogLevel: \"${MADE_UP_LEVEL}\"}\n", "A value read from the environment"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newApplyEnv(t, applyConfig)
			err := os.Remove(a.path)
			if c.text != "" {
				err = os.WriteFile(a.path, []byte(c.text), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			logs := testutil.CaptureLogs(t)
			wantStatus(t, a.post("/api/reload", "{}"), http.StatusAccepted)
			if job := a.job(); job["state"] != "checkfailed" {
				t.Fatalf("job = %v", job)
			}
			if got := logs.String(); !strings.Contains(got, "level=warning") || !strings.Contains(got, "the config was not reloaded") || !strings.Contains(got, c.want) {
				t.Errorf("log: %s", got)
			}
			if strings.Contains(logs.String(), secret) {
				t.Errorf("the log has the value: %s", logs)
			}
		})
	}
}

// A program that was started without a file has nothing to lose by a Reload.
func TestReloadWhereThereNeverWasAFile(t *testing.T) {
	a := newApplyEnv(t, "")
	wantStatus(t, a.post("/api/reload", "{}"), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" {
		t.Errorf("job = %v", job)
	}
}

// A config that Apply put in place and that did not start does not push out the
// one that last ran, however often that is done.
func TestFailedAppliesKeepTheConfigThatRan(t *testing.T) {
	useProgramGlobals(t)
	dir := t.TempDir()
	brokenDBConfig(t, dir)
	a := startApply(t, dir, applyConfig)
	broken := `[{"op":"set","path":["ACARSProcessorSettings","Database"],"value":{"Enabled":true,"Type":"sqlite","SQLiteDatabasePath":"` + filepath.ToSlash(filepath.Join(dir, "broken.db")) + `"}}]`
	wantStatus(t, a.withPassword(goodPassword, broken), http.StatusOK)
	fail := func(what string) {
		t.Helper()
		a.start("apply")
		if job := a.job(); job["state"] != "failed" || job["stage"] != float64(4) {
			t.Fatalf("%s: job = %v", what, job)
		}
		if prev, _ := a.previous(); prev != applyConfig {
			t.Errorf("%s: config.previous.yaml = %q, want what last ran", what, prev)
		}
	}
	fail("the first")
	a.ok(setDebug)
	fail("the second")
	second := a.config()
	a.start("restore")
	if job := a.job(); job["state"] != "done" || a.config() != applyConfig {
		t.Fatalf("restore: job = %v, config.yaml = %q", job, a.config())
	}
	if prev, _ := a.previous(); prev != second {
		t.Errorf("after the restore config.previous.yaml = %q, want what it replaced", prev)
	}
	// What ran in between is kept again.
	a.ok(setDebug)
	a.start("apply")
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("job = %v", job)
	}
	if prev, _ := a.previous(); prev != applyConfig {
		t.Errorf("config.previous.yaml = %q", prev)
	}
}
