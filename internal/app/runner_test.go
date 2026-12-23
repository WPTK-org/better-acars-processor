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
