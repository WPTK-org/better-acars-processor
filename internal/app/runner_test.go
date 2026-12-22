package app_test

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// Stopping the run ends the /events streams of its clients, which the web
// server, still up, would otherwise hold open.
func TestStopEndsEventStreams(t *testing.T) {
	useProgramGlobals(t)
	host := servedHost(t, false)
	if err := host.Start(context.Background(), []byte("Steps: []\n"), t.TempDir(), "events.yaml"); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{}}
	defer client.CloseIdleConnections()
	resp, err := client.Do(signedGet(t, host, "/events"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body := bufio.NewReader(resp.Body)
	if line, err := body.ReadString('\n'); err != nil || line != ": connected\n" {
		t.Fatalf("%q %v", line, err)
	}
	host.Stop()
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, body)
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the stream is still open after Stop")
	}
	// The server goes on, and says there is no run.
	if resp, err := http.DefaultClient.Do(signedGet(t, host, "/events")); err != nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("/events after Stop: %v %v", resp, err)
	} else {
		_ = resp.Body.Close()
	}
}

// A start that fails after the database is open closes it, puts back the
// shutdown context, and leaves no run for the routes to read.
func TestFailedStartCleansUp(t *testing.T) {
	useProgramGlobals(t)
	dir := t.TempDir()
	broken := brokenDBConfig(t, dir)
	host := servedHost(t, false)
	shutdown := core.ShutdownContext
	if err := host.Start(context.Background(), broken, dir, "broken.yaml"); err == nil {
		t.Fatal("the broken config started")
	}
	if sqlDB, err := core.DB.DB(); err != nil || sqlDB.Ping() == nil {
		t.Error("the database is still open")
	}
	if core.ShutdownContext != shutdown {
		t.Error("the shutdown context of the failed start is still in place")
	}
	if host.Run() != nil {
		t.Error("a run is up")
	}
	if resp, err := http.DefaultClient.Do(signedGet(t, host, "/events")); err != nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("/events: %v %v", resp, err)
	} else {
		_ = resp.Body.Close()
	}
	// Nothing was left to stop.
	host.Stop()
	if state, _ := host.State(); state != app.RunFailed {
		t.Errorf("state %s", state)
	}
}
