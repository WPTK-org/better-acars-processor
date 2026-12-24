package core_test

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func llmLimits(t testing.TB, requests, tokens int) {
	t.Helper()
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{
		LLM: core.LLMSettings{DailyRequestLimit: &requests, DailyTokenLimit: &tokens},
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

// Calls made at once share the limits of the day: no two of them take the last
// place.
func TestDailyCapWithCallsAtOnce(t *testing.T) {
	for name, path := range map[string]string{"in memory": "", "in a file": filepath.Join(t.TempDir(), "usage.db")} {
		t.Run(name, func(t *testing.T) {
			llmLimits(t, 10, 100_000)
			testutil.UsageDB(t, path)
			callsAtOnce(t)
		})
	}
}

func TestMariaDBDailyCapWithCallsAtOnce(t *testing.T) {
	llmLimits(t, 10, 100_000)
	testutil.OpenDatabase(t, testutil.MariaDB(t))
	if err := core.DB.AutoMigrate(&core.LLMUsage{}); err != nil {
		t.Fatal(err)
	}
	callsAtOnce(t)
}

// callsAtOnce makes 100 calls on a day that allows 10.
func callsAtOnce(t *testing.T) {
	var let, stopped atomic.Int32
	var calls sync.WaitGroup
	for range 100 {
		calls.Go(func() {
			reserved, err := core.ReserveLLM(500)
			switch {
			case err == nil:
				let.Add(1)
				reserved.Used(700)
			case errors.Is(err, core.ErrLLMCap):
				stopped.Add(1)
			default:
				t.Error(err)
			}
		})
	}
	calls.Wait()
	var usage core.LLMUsage
	if err := core.DB.First(&usage).Error; err != nil {
		t.Fatal(err)
	}
	if let.Load() != 10 || stopped.Load() != 90 || usage.Requests != 10 || usage.Tokens != 7000 {
		t.Errorf("%d calls let through and %d stopped, %+v, want 10 requests and 7000 tokens", let.Load(), stopped.Load(), usage)
	}
}

// A new day has its own limits, and a call that ends after midnight counts for the
// day it began.
func TestDailyCapOverMidnight(t *testing.T) {
	testutil.Bubble(t, func(t *testing.T) {
		llmLimits(t, 10, 1000)
		testutil.UsageDB(t, "")
		now := time.Now().UTC()
		time.Sleep(now.Truncate(24 * time.Hour).Add(24*time.Hour - time.Second).Sub(now))
		late, err := core.ReserveLLM(900)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := core.ReserveLLM(900); !errors.Is(err, core.ErrLLMCap) {
			t.Errorf("a second call before midnight: %v", err)
		}
		time.Sleep(2 * time.Second)
		if _, err := core.ReserveLLM(900); err != nil {
			t.Errorf("a call after midnight: %v", err)
		}
		late.Used(100)
		var days []core.LLMUsage
		if err := core.DB.Order("day").Find(&days).Error; err != nil {
			t.Fatal(err)
		}
		if len(days) != 2 || days[0].Tokens != 100 || days[1].Tokens != 900 {
			t.Errorf("%+v, want 100 tokens on the first day and 900 on the second", days)
		}
	})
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
	for name, held := range map[string]bool{"refused": false, "timed out": true} {
		t.Run(name, func(t *testing.T) {
			testutil.Bubble(t, func(t *testing.T) {
				s := testutil.LLMEnv(t, core.LLMSettings{})
				server := stalled(t, s)
				if !held {
					server.Respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
				}
				if _, _, err := testutil.LLMFilter(server.URL).Filter(s, testutil.ReceivedMessage()); err == nil {
					t.Fatal("no error")
				}
				var usage core.LLMUsage
				if err := core.DB.First(&usage).Error; err != nil {
					t.Fatal(err)
				}
				if usage.Requests != 1 || (usage.Tokens > 0) != held {
					t.Errorf("usage %+v", usage)
				}
			})
		})
	}
}

// A call that never had a connection sent nothing, whatever stopped it.
func TestLLMCallWithoutAConnectionIsNotCounted(t *testing.T) {
	fastRetries(t)
	answers := testutil.FakeModel(t, testutil.Yes)
	untrusted := httptest.NewUnstartedServer(answers.Config.Handler)
	untrusted.Config.ErrorLog = log.New(io.Discard, "", 0)
	untrusted.StartTLS()
	t.Cleanup(untrusted.Close)
	proxy, err := url.Parse(testutil.DownURL(t))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		address string
		client  *http.Client
	}{
		"nothing listens":           {testutil.DownURL(t), nil},
		"https to a plain port":     {strings.Replace(answers.URL, "http:", "https:", 1), nil},
		"a refused certificate":     {untrusted.URL, nil},
		"a proxy that is not there": {answers.URL, &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}},
	} {
		t.Run(name, func(t *testing.T) {
			s := testutil.LLMEnv(t, core.LLMSettings{})
			if tc.client != nil {
				core.LLMStateOf(s).UseClient(tc.client)
			}
			if _, _, err := testutil.LLMFilter(tc.address).Filter(s, testutil.ReceivedMessage()); err == nil {
				t.Fatal("no error")
			}
			if n := len(answers.All()); n != 0 {
				t.Fatalf("%d requests", n)
			}
			if u := usage(t); u.Requests != 0 || u.Tokens != 0 {
				t.Errorf("nothing was sent, and the day counts %+v", u)
			}
		})
	}
}

// A machine that drops the connection request, as a firewall does: Timeout ends
// the call before the dial fails.
func TestLLMCallThatGetsNoAnswerToItsDialIsNotCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testutil.LLMEnv(t, core.LLMSettings{})
		core.LLMStateOf(s).UseClient(&http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
		}})
		_, _, err := testutil.LLMFilter("http://model.invalid").Filter(s, testutil.ReceivedMessage())
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if u := usage(t); u.Requests != 0 || u.Tokens != 0 {
			t.Errorf("nothing was sent, and the day counts %+v", u)
		}
	})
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
