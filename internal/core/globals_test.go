package core_test

import (
	"context"
	"sync"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// The shutdown context is read from every goroutine of a run, and a run that
// outlives its stop reads it while the next one sets it.
func TestShutdownAccessor(t *testing.T) {
	first, cancelFirst := context.WithCancel(context.Background())
	restoreFirst := core.SetShutdown(first)
	t.Cleanup(restoreFirst)
	if core.Shutdown() != first {
		t.Fatal("Shutdown did not return what SetShutdown set")
	}
	second, cancelSecond := context.WithCancel(context.Background())
	restoreSecond := core.SetShutdown(second)
	cancelSecond()
	if core.Shutdown().Err() == nil {
		t.Error("the second context is cancelled and Shutdown does not say so")
	}
	restoreSecond()
	if core.Shutdown() != first || core.Shutdown().Err() != nil {
		t.Error("restore did not put the previous context back")
	}
	cancelFirst()
	if core.Shutdown().Err() == nil {
		t.Error("a cancelled context is not reported as cancelled")
	}

	// Readers and writers at once; the race detector in CI is the check.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 200 {
				_ = core.Shutdown().Err()
			}
		}()
		go func() {
			defer wg.Done()
			for range 200 {
				core.SetShutdown(context.Background())()
			}
		}()
	}
	wg.Wait()
}
