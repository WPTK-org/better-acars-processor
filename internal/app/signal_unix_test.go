//go:build unix

package app_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// SIGHUP loads the file on disk again, as Reload does, and writes nothing.
func TestSighupReloads(t *testing.T) {
	useProgramGlobals(t)
	host := servedHost(t, false)
	dir := t.TempDir()
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(core.ConfigFilePath, []byte(applyConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := host.Start(context.Background(), []byte(applyConfig), dir, core.ConfigFilePath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Stop)
	edited := applyConfig + "  - Filter:\n      Builtin:\n        StationID: TEST-3\n"
	if err := os.WriteFile(core.ConfigFilePath, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the file to be loaded again", func() bool {
		job, _ := host.Status().Apply.(*app.ApplyJob)
		return job != nil && job.Kind == "reload" && job.State == "done"
	})
	if got := host.Status().Run.ID; got != 2 {
		t.Errorf("run %d, want the second", got)
	}
	if steps := host.Status().Counts.Steps; len(steps) != 2 {
		t.Errorf("steps = %v", steps)
	}
	if data, _ := os.ReadFile(core.ConfigFilePath); string(data) != edited {
		t.Error("SIGHUP wrote config.yaml")
	}
	if _, err := os.Stat(filepath.Join(dir, "config.previous.yaml")); err == nil {
		t.Error("SIGHUP wrote config.previous.yaml")
	}
}

// SIGHUP drops the sends that wait out a delay, as nobody is there to be asked,
// and a Reload that is asked for with none of that leave is refused by them.
func TestSighupDropsWaitingSends(t *testing.T) {
	useProgramGlobals(t)
	host := servedHost(t, false)
	fake := testutil.NewFakeServer(t)
	text := "ACARSProcessorSettings: {LogLevel: warn}\nSteps:\n  - Send: {Webhook: {URL: " + fake.URL + ", Method: POST, PayloadGoTemplate: x, Delay: 1h}}\n"
	dir := t.TempDir()
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(core.ConfigFilePath, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := host.Start(context.Background(), []byte(text), dir, core.ConfigFilePath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Stop)
	q := host.Run().Queue
	app.Ingest("test", "", []byte(strings.TrimSpace(line(madeUpACARS, "MADE UP"))), q, q.Add)
	waitFor(t, "a delayed send to wait", func() bool { return host.Status().Counts.WaitingDelayed == 1 })
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the reload", func() bool {
		job, _ := host.Status().Apply.(*app.ApplyJob)
		return job != nil && job.Kind == "reload" && job.State == "done"
	})
	if n := host.Status().Counts.WaitingDelayed; n != 0 {
		t.Errorf("%d sends still wait after the reload", n)
	}
	if host.Status().Run.ID != 2 {
		t.Errorf("run %d, want the second", host.Status().Run.ID)
	}
}

// A Host whose Serve failed is not closed by anyone, so it must not go on
// answering SIGHUP beside the next Host.
func TestSighupIgnoredAfterFailedServe(t *testing.T) {
	useProgramGlobals(t)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(core.ConfigFilePath, []byte(applyConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	failed := app.NewHost(app.HostOptions{Listen: taken.Addr().String(), ConfigDir: t.TempDir()})
	if err := failed.Serve(); err == nil {
		failed.Close()
		t.Fatal("a taken address did not stop the server")
	}
	live := servedHost(t, false)
	// A second signal that arrives after the first is handled is a barrier: the
	// live Host has seen the first by then, and so has any watch left running.
	seen := ""
	for range 2 {
		if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
		// A job of its own, not the end of the one before.
		waitFor(t, "the live Host to reload", func() bool {
			job, _ := live.Status().Apply.(*app.ApplyJob)
			return job != nil && job.ID != seen && job.State != "running"
		})
		job, _ := live.Status().Apply.(*app.ApplyJob)
		seen = job.ID
	}
	time.Sleep(200 * time.Millisecond)
	if job, _ := failed.Status().Apply.(*app.ApplyJob); job != nil {
		t.Errorf("the Host that did not start reloaded: %+v", job)
	}
	live.Stop()
}
