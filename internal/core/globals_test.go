package core_test

import (
	"context"
	"net/http"
	"net/http/httptest"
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

// A restore undoes only its own set: one that runs after a newer run has set its
// context leaves that one in place.
func TestShutdownRestoreOnlyUndoesItsOwnSet(t *testing.T) {
	base := core.Shutdown()
	first, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	restoreFirst := core.SetShutdown(first)
	second, cancelSecond := context.WithCancel(context.Background())
	defer cancelSecond()
	restoreSecond := core.SetShutdown(second)

	// The older run ends late: the newer one keeps its stop signal.
	restoreFirst()
	if core.Shutdown() != second {
		t.Fatal("the older run's restore replaced the newer run's context")
	}
	cancelSecond()
	if core.Shutdown().Err() == nil {
		t.Error("the newer run lost its stop signal")
	}
	// The newer run's restore puts back what it found, which was the first.
	restoreSecond()
	if core.Shutdown() != first {
		t.Error("the newer run's restore did not put back what it replaced")
	}
	restoreFirst()
	if core.Shutdown() != base {
		t.Error("the first run's restore did not put back the original context")
	}
}

// The status of a reply is noted on the send try of the request's context, the
// last one wins, and TakeStatus forgets it.
func TestReplyStatusNotedOnTheSendRef(t *testing.T) {
	status := http.StatusAccepted
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	defer server.Close()
	ref := &core.SendRef{}

	do := func(wantStatus int) {
		t.Helper()
		req, err := core.NewRequestFor(ref, http.MethodGet, server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, _, got, _ := core.DoRequestStatus(req, core.ReplyLimit)
		if got != wantStatus {
			t.Fatalf("DoRequestStatus returned %d, want %d", got, wantStatus)
		}
	}
	do(http.StatusAccepted)
	status = http.StatusBadGateway
	do(http.StatusBadGateway)
	if got := ref.TakeStatus(); got != http.StatusBadGateway {
		t.Errorf("took %d, want the last status, %d", got, http.StatusBadGateway)
	}
	if got := ref.TakeStatus(); got != 0 {
		t.Errorf("took %d again, want 0", got)
	}

	// No ref, or a context without one, notes nothing and does not panic.
	var none *core.SendRef
	if none.TakeStatus() != 0 {
		t.Error("a nil ref has a status")
	}
	core.NoteReplyStatus(context.Background(), 500)
	core.NoteReplyStatus(core.WithSendRef(context.Background(), nil), 500)
	req, err := core.NewRequestFor(nil, http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := core.DoRequestStatus(req, core.ReplyLimit); err == nil {
		t.Error("a 502 is not an error")
	}
	if got := ref.TakeStatus(); got != 0 {
		t.Errorf("a request of no ref changed the status: %d", got)
	}
}

// A 429 through RefuseRateLimits is an error, and the status is noted.
func TestRefuseRateLimitsNotesTheStatus(t *testing.T) {
	status := http.StatusTooManyRequests
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	defer server.Close()
	ref := &core.SendRef{}
	req, err := http.NewRequestWithContext(core.WithSendRef(context.Background(), ref), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: core.RefuseRateLimits{}}
	if resp, err := client.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatal("a 429 was not refused")
	}
	if got := ref.TakeStatus(); got != http.StatusTooManyRequests {
		t.Errorf("noted %d, want 429", got)
	}
	// Another status passes through and is noted.
	status = http.StatusOK
	req, _ = http.NewRequestWithContext(core.WithSendRef(context.Background(), ref), http.MethodGet, server.URL, nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := ref.TakeStatus(); got != http.StatusOK {
		t.Errorf("noted %d, want 200", got)
	}
}
