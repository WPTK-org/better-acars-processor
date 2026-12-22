package main

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// usageDB is a database with the usage table, on disk when path is not empty.
func usageDB(t testing.TB, path string) {
	t.Helper()
	openDB(t, path)
	if err := db.AutoMigrate(&LLMUsage{}); err != nil {
		t.Fatal(err)
	}
}

func llmLimits(t testing.TB, requests, tokens int) {
	t.Helper()
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{
		LLM: LLMSettings{DailyRequestLimit: requests, DailyTokenLimit: tokens},
	}})
}

// The cap counts requests and tokens, holds a call's worst case while it runs
// and keeps the count over a restart.
func TestDailyCap(t *testing.T) {
	llmLimits(t, 3, 1000)
	path := filepath.Join(t.TempDir(), "usage.db")
	usageDB(t, path)

	first, err := reserveLLM(600)
	if err != nil {
		t.Fatal(err)
	}
	// A second call at once would go past the tokens.
	if _, err := reserveLLM(600); !errors.Is(err, errLLMCap) {
		t.Fatalf("second reservation: %v", err)
	}
	first.used(100)
	if _, err := reserveLLM(600); err != nil {
		t.Fatalf("after the first settled: %v", err)
	}
	// A call that never left is not counted.
	unsent, err := reserveLLM(100)
	if err != nil {
		t.Fatal(err)
	}
	unsent.notSent()

	// The same file again, as after a restart.
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	usageDB(t, path)
	var usage LLMUsage
	if err := db.First(&usage).Error; err != nil {
		t.Fatal(err)
	}
	if usage.Requests != 2 || usage.Tokens != 700 {
		t.Errorf("usage %+v, want 2 requests and 700 tokens", usage)
	}
	if _, err := reserveLLM(1); err != nil {
		t.Errorf("third request: %v", err)
	}
	if _, err := reserveLLM(1); !errors.Is(err, errLLMCap) {
		t.Errorf("fourth request: %v", err)
	}
}

func TestBreaker(t *testing.T) {
	now := time.Unix(0, 0)
	b := &llmBreaker{now: func() time.Time { return now }}
	for range breakerFailures {
		if !b.allow() {
			t.Fatal("open too early")
		}
		b.failed(0)
	}
	if b.allow() {
		t.Fatal("still closed after repeated failures")
	}
	now = now.Add(breakerPause)
	if !b.allow() {
		t.Fatal("no trial call after the pause")
	}
	if b.allow() {
		t.Fatal("more than one trial call")
	}
	b.succeeded()
	if !b.allow() {
		t.Fatal("not closed by a success")
	}
}

func TestReplyCacheIsBounded(t *testing.T) {
	c := newReplyCache(2)
	c.put("a", "1")
	c.put("b", "2")
	c.put("c", "3")
	if _, ok := c.get("a"); ok {
		t.Error("the oldest reply was kept")
	}
	if v, ok := c.get("c"); !ok || v != "3" {
		t.Errorf("c = %q, %v", v, ok)
	}
}

// A refused call used no tokens, a call that timed out may have.
func TestLLMTokensOfAFailedCall(t *testing.T) {
	for name, tc := range map[string]struct {
		server func(t *testing.T) *fakeServer
		held   bool
	}{
		"refused": {func(t *testing.T) *fakeServer {
			f := newFakeServer(t)
			f.respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
			return f
		}, false},
		"timed out": {stalled, true},
	} {
		t.Run(name, func(t *testing.T) {
			s := llmEnv(t, LLMSettings{})
			f := llmFilter(tc.server(t).URL)
			f.Timeout = 1
			if _, _, err := f.Filter(s, receivedMessage()); err == nil {
				t.Fatal("no error")
			}
			var usage LLMUsage
			if err := db.First(&usage).Error; err != nil {
				t.Fatal(err)
			}
			if usage.Requests != 1 || (usage.Tokens > 0) != tc.held {
				t.Errorf("usage %+v", usage)
			}
		})
	}
}

func TestBreakerWaitsAsAsked(t *testing.T) {
	s := llmEnv(t, LLMSettings{})
	server := newFakeServer(t)
	server.respond = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusTooManyRequests)
	}
	f := llmFilter(server.URL)
	for _, text := range []string{"ONE", "TWO", "THREE"} {
		m := receivedMessage()
		m[ACARSProcessorPrefix+"MessageText"] = text
		_, _, _ = f.Filter(s, m)
	}
	if n := len(server.all()); n != 1 {
		t.Errorf("%d requests", n)
	}
	b := llmStateOf(s).breaker(f.URL + "\n" + f.Model)
	b.now = func() time.Time { return time.Now().Add(11 * time.Minute) }
	if !b.allow() {
		t.Error("still closed after Retry-After")
	}
}

// With the breaker open, a call does not wait for a turn first.
func TestOpenBreakerDoesNotQueue(t *testing.T) {
	s := llmEnv(t, LLMSettings{})
	f := llmFilter(downURL(t))
	f.Timeout = 1
	state := llmStateOf(s)
	b := state.breaker(f.URL + "\n" + f.Model)
	for range breakerFailures {
		b.failed(0)
	}
	// All turns are taken.
	state.slots <- struct{}{}
	_, err := state.call(f.LLMEndpoint, nil, 1)
	if !errors.Is(err, errNotAsked) || !strings.Contains(err.Error(), "keeps failing") {
		t.Errorf("error %v", err)
	}
}

// A call already in flight that succeeds does not end what Retry-After asked.
func TestBreakerKeepsRetryAfterOverASuccess(t *testing.T) {
	now := time.Unix(0, 0)
	b := &llmBreaker{now: func() time.Time { return now }}
	b.failed(10 * time.Minute)
	b.succeeded()
	if b.open() != true || b.allow() {
		t.Fatal("a success cancelled Retry-After")
	}
	now = now.Add(10 * time.Minute)
	if !b.allow() {
		t.Error("still closed afterwards")
	}
}
