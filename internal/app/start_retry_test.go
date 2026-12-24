package app_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"go.uber.org/goleak"
)

// lateDatabase is a config whose database cannot be opened until release is
// called: a folder has its name.
func lateDatabase(t *testing.T) (content string, release func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "messages.db")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return "ACARSProcessorSettings: {LogLevel: info, Database: {Enabled: true, SQLiteDatabasePath: '" + filepath.ToSlash(path) + "'}}\nSteps: []\n",
		func() {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
}

// After a power cut the program is often up before its database server. With the
// web interface on it said so and received nothing until somebody looked.
func TestADatabaseThatComesUpLateIsUsed(t *testing.T) {
	content, release := lateDatabase(t)
	useStartFlags(t, content)
	t.Cleanup(app.SetStartRetry(time.Millisecond, 20*time.Millisecond))
	logs := captureLog(t)
	served, stop := runUntilServing(t, logs)
	waitFor(t, "a second try", func() bool { return logs.Count("unable to start") > 1 })
	release()
	waitFor(t, "the run", func() bool {
		client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		resp, err := client.Get("http://" + served + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	if code := stop(); code != 0 {
		t.Errorf("exit %d", code)
	}
}

// Without the web interface there is nothing to say why, so the program ends as
// before, and whatever started it starts it again.
func TestWithoutAWebInterfaceALateDatabaseEndsTheProgram(t *testing.T) {
	content, _ := lateDatabase(t)
	useStartFlags(t, content)
	app.ListenFlag = app.ListenOff
	captureLog(t)
	if code := app.RunProgram(t.Context(), false, ""); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
}

// The wait for the database ends with a start of another config, a stop, or the
// Host, and nothing waits for a database that was opened and could not be
// migrated: each try would write another backup.
func TestTheWaitForTheDatabaseEnds(t *testing.T) {
	for name, end := range map[string]func(*app.Host){
		"another start": func(host *app.Host) {
			if err := host.Start(context.Background(), []byte("Steps: []\n"), t.TempDir(), "good.yaml"); err != nil {
				t.Error(err)
			}
			host.Stop()
		},
		"a stop":   (*app.Host).Stop,
		"the host": (*app.Host).Close,
	} {
		t.Run(name, func(t *testing.T) {
			useProgramGlobals(t)
			captureLog(t)
			t.Cleanup(app.SetStartRetry(time.Hour, time.Hour))
			content, _ := lateDatabase(t)
			host := app.NewHost(app.HostOptions{ConfigDir: t.TempDir()})
			t.Cleanup(host.Close)
			before := goleak.IgnoreCurrent()
			if err := host.Start(context.Background(), []byte(content), t.TempDir(), "late.yaml"); err == nil {
				t.Fatal("started without its database")
			}
			if _, lines := host.State(); !strings.Contains(strings.Join(lines, "\n"), "tries again by itself") {
				t.Errorf("the status says %q, want also that it tries again", lines)
			}
			end(host)
			if err := goleak.Find(before); err != nil {
				t.Errorf("still waiting: %v", err)
			}
		})
	}
	t.Run("a migration that failed", func(t *testing.T) {
		useProgramGlobals(t)
		captureLog(t)
		t.Cleanup(app.SetStartRetry(time.Hour, time.Hour))
		host := app.NewHost(app.HostOptions{ConfigDir: t.TempDir()})
		t.Cleanup(host.Close)
		dir := t.TempDir()
		content := brokenDBConfig(t, dir)
		before := goleak.IgnoreCurrent()
		if err := host.Start(context.Background(), content, dir, "bad.yaml"); err == nil {
			t.Fatal("started")
		}
		if err := goleak.Find(before); err != nil {
			t.Errorf("waiting to migrate again: %v", err)
		}
	})
}
