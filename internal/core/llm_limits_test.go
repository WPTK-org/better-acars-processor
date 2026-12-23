package core_test

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func llmLimits(t testing.TB, requests, tokens int) {
	t.Helper()
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{
		LLM: core.LLMSettings{DailyRequestLimit: requests, DailyTokenLimit: tokens},
	}})
}

// The cap counts requests and tokens, holds a call's worst case while it runs
// and keeps the count over a restart.
func TestDailyCap(t *testing.T) {
	llmLimits(t, 3, 1000)
	path := filepath.Join(t.TempDir(), "usage.db")
	testutil.UsageDB(t, path)

	first, err := core.ReserveLLM(600)
	if err != nil {
		t.Fatal(err)
	}
	// A second call at once would go past the tokens.
	if _, err := core.ReserveLLM(600); !errors.Is(err, core.ErrLLMCap) {
		t.Fatalf("second reservation: %v", err)
	}
	first.Used(100)
	if _, err := core.ReserveLLM(600); err != nil {
		t.Fatalf("after the first settled: %v", err)
	}
	// A call that never left is not counted.
	unsent, err := core.ReserveLLM(100)
	if err != nil {
		t.Fatal(err)
	}
	unsent.NotSent()

	// The same file again, as after a restart.
	sqlDB, err := core.DB.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	testutil.UsageDB(t, path)
	var usage core.LLMUsage
	if err := core.DB.First(&usage).Error; err != nil {
		t.Fatal(err)
	}
	if usage.Requests != 2 || usage.Tokens != 700 {
		t.Errorf("usage %+v, want 2 requests and 700 tokens", usage)
	}
	if _, err := core.ReserveLLM(1); err != nil {
		t.Errorf("third request: %v", err)
	}
	if _, err := core.ReserveLLM(1); !errors.Is(err, core.ErrLLMCap) {
		t.Errorf("fourth request: %v", err)
	}
}

func TestBreaker(t *testing.T) {
	now := time.Unix(0, 0)
	b := &core.LLMBreaker{Now: func() time.Time { return now }}
	for range core.BreakerFailures {
		if !b.Allow() {
			t.Fatal("open too early")
		}
		b.Failed(0)
	}
	if b.Allow() {
		t.Fatal("still closed after repeated failures")
	}
	now = now.Add(core.BreakerPause)
	if !b.Allow() {
		t.Fatal("no trial call after the pause")
	}
	if b.Allow() {
		t.Fatal("more than one trial call")
	}
	b.Succeeded()
	if !b.Allow() {
		t.Fatal("not closed by a success")
	}
}

func TestReplyCacheIsBounded(t *testing.T) {
	c := core.NewReplyCache(2)
	c.Put("a", "1")
	c.Put("b", "2")
	c.Put("c", "3")
	if _, ok := c.Get("a"); ok {
		t.Error("the oldest reply was kept")
	}
	if v, ok := c.Get("c"); !ok || v != "3" {
		t.Errorf("c = %q, %v", v, ok)
	}
}

// A refused call used no tokens, a call that timed out may have.
func TestLLMTokensOfAFailedCall(t *testing.T) {
	for name, tc := range map[string]struct {
		server func(t *testing.T) *testutil.FakeServer
		held   bool
	}{
		"refused": {func(t *testing.T) *testutil.FakeServer {
			f := testutil.NewFakeServer(t)
			f.Respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
			return f
		}, false},
		"timed out": {stalled, true},
	} {
		t.Run(name, func(t *testing.T) {
			s := testutil.LLMEnv(t, core.LLMSettings{})
			f := testutil.LLMFilter(tc.server(t).URL)
			f.Timeout = 1
			if _, _, err := f.Filter(s, testutil.ReceivedMessage()); err == nil {
				t.Fatal("no error")
			}
			var usage core.LLMUsage
			if err := core.DB.First(&usage).Error; err != nil {
				t.Fatal(err)
			}
			if usage.Requests != 1 || (usage.Tokens > 0) != tc.held {
				t.Errorf("usage %+v", usage)
			}
		})
	}
}

// Nothing reaches the service when the proxy cannot be connected to.
func TestLLMProxyFailureIsNotCounted(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	r, err := core.ReserveLLM(100)
	if err != nil {
		t.Fatal(err)
	}
	core.Settle(r, &url.Error{Op: "Post", URL: "http://192.0.2.1", Err: &net.OpError{Op: "proxyconnect", Err: errors.New("refused")}})
	var usage core.LLMUsage
	if err := core.DB.First(&usage).Error; err != nil {
		t.Fatal(err)
	}
	if usage.Requests != 0 || usage.Tokens != 0 {
		t.Errorf("usage %+v", usage)
	}
}

func TestBreakerWaitsAsAsked(t *testing.T) {
	s := testutil.LLMEnv(t, core.LLMSettings{})
	server := testutil.NewFakeServer(t)
	server.Respond = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusTooManyRequests)
	}
	f := testutil.LLMFilter(server.URL)
	for _, text := range []string{"ONE", "TWO", "THREE"} {
		m := testutil.ReceivedMessage()
		m[core.ACARSProcessorPrefix+"MessageText"] = text
		_, _, _ = f.Filter(s, m)
	}
	if n := len(server.All()); n != 1 {
		t.Errorf("%d requests", n)
	}
	b := core.LLMStateOf(s).Breaker(f.URL + "\n" + f.Model)
	b.Now = func() time.Time { return time.Now().Add(11 * time.Minute) }
	if !b.Allow() {
		t.Error("still closed after Retry-After")
	}
}

// With the breaker open, a call does not wait for a turn first.
func TestOpenBreakerDoesNotQueue(t *testing.T) {
	s := testutil.LLMEnv(t, core.LLMSettings{})
	f := testutil.LLMFilter(testutil.DownURL(t))
	f.Timeout = 1
	state := core.LLMStateOf(s)
	b := state.Breaker(f.URL + "\n" + f.Model)
	for range core.BreakerFailures {
		b.Failed(0)
	}
	// All turns are taken.
	state.Slots <- struct{}{}
	_, err := state.Call(f.LLMEndpoint, nil, 1)
	if !errors.Is(err, core.ErrNotAsked) || !strings.Contains(err.Error(), "keeps failing") {
		t.Errorf("error %v", err)
	}
}

// A call already in flight that succeeds does not end what Retry-After asked.
func TestBreakerKeepsRetryAfterOverASuccess(t *testing.T) {
	now := time.Unix(0, 0)
	b := &core.LLMBreaker{Now: func() time.Time { return now }}
	b.Failed(10 * time.Minute)
	b.Succeeded()
	if b.Open() != true || b.Allow() {
		t.Fatal("a success cancelled Retry-After")
	}
	now = now.Add(10 * time.Minute)
	if !b.Allow() {
		t.Error("still closed afterwards")
	}
}
