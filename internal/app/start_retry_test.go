package app_test

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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

// A database server that takes a connection and says nothing holds each try for a
// minute. Meanwhile the state stays that of the start that failed, for whoever
// watches /healthz, and neither a stop nor another config waits for the try.
func TestATryAtASilentDatabaseServerHoldsNothing(t *testing.T) {
	for name, end := range map[string]func(*app.Host) error{
		"a stop": func(host *app.Host) error { host.Stop(); return nil },
		// As an Apply and a Restore do.
		"another config": func(host *app.Host) error {
			_, err := host.Restart(context.Background(), []byte("Steps: []\n"), t.TempDir(), "good.yaml")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			useProgramGlobals(t)
			logs := captureLog(t)
			t.Cleanup(app.SetStartRetry(time.Millisecond, time.Millisecond))
			l := listen(t, "127.0.0.1:0")
			var silent atomic.Bool
			asked := make(chan net.Conn, 100)
			go func() {
				for {
					c, err := l.Accept()
					if err != nil {
						return
					}
					if silent.Load() {
						asked <- c
					} else {
						_ = c.Close()
					}
				}
			}()
			content := "ACARSProcessorSettings: {LogLevel: info, Database: {Enabled: true, Type: mariadb, ConnectionString: 'user:made-up@tcp(" + l.Addr().String() + ")/messages'}}\nSteps: []\n"
			host := servedHost(t, false)
			if err := host.Start(context.Background(), []byte(content), t.TempDir(), "silent.yaml"); err == nil {
				t.Fatal("started without its database")
			}
			waitFor(t, "a try that fails", func() bool { return logs.Count("cannot be opened yet") > 0 })
			silent.Store(true)
			conn := <-asked
			defer func() { _ = conn.Close() }()
			if code, _, err := healthz(host); err != nil || code != http.StatusServiceUnavailable {
				t.Errorf("/healthz answers %d during a try, %v", code, err)
			}
			// Each start is a run, reads the config again and counts the recording.
			if id := host.Status().Run.ID; id != 1 {
				t.Errorf("the tries made %d starts, want none after the first", id-1)
			}
			ended := make(chan error, 1)
			go func() { ended <- end(host) }()
			select {
			case err := <-ended:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("still waiting for the try")
			}
			host.Stop()
		})
	}
}
