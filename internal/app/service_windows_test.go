package app

import (
	"context"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"golang.org/x/sys/windows/svc"
)

// A stop from the service manager ends the program through its context, and
// Execute returns only when it has finished.
func TestServiceStop(t *testing.T) {
	for _, command := range []svc.Cmd{svc.Stop, svc.Shutdown} {
		finished := false
		h := &serviceHandler{serve: func(ctx context.Context) int {
			<-ctx.Done()
			finished = true
			return 0
		}}
		requests := make(chan svc.ChangeRequest)
		status := make(chan svc.Status, 10)
		type result struct {
			specific bool
			code     uint32
		}
		returned := make(chan result)
		go func() {
			specific, code := h.Execute(nil, requests, status)
			returned <- result{specific, code}
		}()
		requests <- svc.ChangeRequest{Cmd: command}
		if r := <-returned; r.specific || r.code != 0 || !finished {
			t.Errorf("%v: returned %v with serve finished %t", command, r, finished)
		}
		for _, want := range []svc.State{svc.StartPending, svc.Running, svc.StopPending} {
			if got := <-status; got.State != want {
				t.Errorf("%v: state %v, want %v", command, got.State, want)
			}
		}
	}
}

// A program that ends by itself, such as on a bad config, reports its code.
func TestServiceExitCode(t *testing.T) {
	h := &serviceHandler{serve: func(context.Context) int { return config.ExitConfig }}
	specific, code := h.Execute(nil, nil, make(chan svc.Status, 10))
	if !specific || code != config.ExitConfig || h.code != config.ExitConfig {
		t.Errorf("returned %t %d, code %d", specific, code, h.code)
	}
}
