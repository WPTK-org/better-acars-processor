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

// Overlapping sets end in either order, each restore called once: the other
// run's context stays current while it is live, and the original is back when
// both have ended.
func TestShutdownRestoreOnlyUndoesItsOwnSet(t *testing.T) {
	for _, olderFirst := range []bool{true, false} {
		base := core.Shutdown()
		a, cancelA := context.WithCancel(context.Background())
		restoreA := core.SetShutdown(a)
		b, cancelB := context.WithCancel(context.Background())
		restoreB := core.SetShutdown(b)

		first, second, secondCtx := restoreB, restoreA, a
		if olderFirst {
			first, second, secondCtx = restoreA, restoreB, b
		}
		first()
		if core.Shutdown() != secondCtx {
			t.Fatalf("olderFirst=%v: the other run's context is not current while it is live", olderFirst)
		}
		cancelA()
		cancelB()
		second()
		if core.Shutdown() != base || core.Shutdown().Err() != nil {
			t.Errorf("olderFirst=%v: after both runs ended Shutdown is not the original context", olderFirst)
		}
	}
}

// A restore that has been used does nothing when it is called again, even while
// another set is live: it must not remove the other's entry or put back an old one.
func TestShutdownUsedRestoreChangesNothing(t *testing.T) {
	a, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	restoreA := core.SetShutdown(a)
	b, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	restoreB := core.SetShutdown(b)
	restoreA()
	restoreA()
	restoreA()
	if core.Shutdown() != b {
		t.Fatal("a used restore, called again, changed the live set")
	}
	c, cancelC := context.WithCancel(context.Background())
	defer cancelC()
	restoreC := core.SetShutdown(c)
	restoreA()
	if core.Shutdown() != c {
		t.Fatal("a used restore, called again, changed what is current")
	}
	restoreC()
	if core.Shutdown() != b {
		t.Fatal("the set below was not current after the newest ended")
	}
	restoreB()
	restoreB()
	if core.Shutdown().Err() != nil {
		t.Fatal("no run is live and Shutdown is cancelled")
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
