package app_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// A start that fails after the database is open closes it, puts back the
// shutdown context, and leaves no run for the routes to read.
func TestFailedStartCleansUp(t *testing.T) {
	useProgramGlobals(t)
	dir := t.TempDir()
	broken := brokenDBConfig(t, dir)
	host := servedHost(t, false)
	shutdown := core.Shutdown()
	if err := host.Start(context.Background(), broken, dir, "broken.yaml"); err == nil {
		t.Fatal("the broken config started")
	}
	if sqlDB, err := core.DB.DB(); err != nil || sqlDB.Ping() == nil {
		t.Error("the database is still open")
	}
	if core.Shutdown() != shutdown {
		t.Error("the shutdown context of the failed start is still in place")
	}
	if host.Run() != nil {
		t.Error("a run is up")
	}
	if resp, err := http.DefaultClient.Do(signedGet(t, host, "/api/tracks")); err != nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("/api/tracks: %v %v", resp, err)
	} else {
		_ = resp.Body.Close()
	}
	// Nothing was left to stop.
	host.Stop()
	if state, _ := host.State(); state != app.RunFailed {
		t.Errorf("state %s", state)
	}
}

// Between runs core.Shutdown() is a live context, not the cancelled one of the
// run that ended: work that outlives its run is not cut short by that stop
// signal, and the next start makes a context of its own.
func TestShutdownContextIsLiveBetweenRuns(t *testing.T) {
	useProgramGlobals(t)
	host := servedHost(t, false)
	data := []byte("ACARSProcessorSettings: {LogLevel: warn}\nSteps: []\n")
	if err := host.Start(context.Background(), data, t.TempDir(), "first.yaml"); err != nil {
		t.Fatal(err)
	}
	first := core.Shutdown()
	if first.Err() != nil {
		t.Fatal("the context of a live run is cancelled")
	}
	host.Stop()
	if err := core.Shutdown().Err(); err != nil {
		t.Errorf("after Stop returned, Shutdown is cancelled: %v", err)
	}
	if first.Err() == nil {
		t.Error("the stopped run's own context was not cancelled")
	}
	if err := host.Start(context.Background(), data, t.TempDir(), "second.yaml"); err != nil {
		t.Fatal(err)
	}
	if core.Shutdown() == first || core.Shutdown().Err() != nil {
		t.Error("the second run did not make a live context of its own")
	}
	host.Stop()
	if core.Shutdown().Err() != nil {
		t.Error("after the second Stop, Shutdown is cancelled")
	}
}
