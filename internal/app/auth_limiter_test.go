package app

import (
	"fmt"
	"testing"
	"time"
)

func TestClientKey(t *testing.T) {
	for addr, want := range map[string]string{
		"192.0.2.1":              "192.0.2.1",
		"::ffff:192.0.2.1":       "192.0.2.1",
		"2001:db8:1:2::1":        "2001:db8:1:2::/64",
		"2001:db8:1:2:aaaa::bbb": "2001:db8:1:2::/64",
		"2001:db8:1:3::1":        "2001:db8:1:3::/64",
		"fe80::1%eth0":           "fe80::/64",
	} {
		if got := LimiterClientKey(addr); got != want {
			t.Errorf("%s: key %q, want %q", addr, got, want)
		}
	}
}

func TestLimiterWindows(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := newLimiter(func() time.Time { return now })
	for i := 0; i < clientFreeTries; i++ {
		if _, _, ok := l.reserve("a", false); !ok {
			t.Fatalf("try %d was refused", i+1)
		}
	}
	if _, wait, ok := l.reserve("a", false); ok || wait != clientRetryAfter {
		t.Errorf("sixth try: ok %t, wait %v", ok, wait)
	}
	now = now.Add(10 * time.Second)
	if _, wait, ok := l.reserve("a", false); ok || wait != 20*time.Second {
		t.Errorf("after 10 s: ok %t, wait %v", ok, wait)
	}
	// Another client is not held back.
	if _, _, ok := l.reserve("b", false); !ok {
		t.Error("another client was refused")
	}
	now = now.Add(20 * time.Second)
	try, _, ok := l.reserve("a", false)
	if !ok {
		t.Fatal("no try after the wait")
	}
	// Used again at once: one try per wait, not a new burst.
	if _, _, ok := l.reserve("a", false); ok {
		t.Error("two tries in one wait")
	}
	// A right guess gives the client its tries back.
	l.refund(try)
	for i := 0; i < clientFreeTries; i++ {
		if _, _, ok := l.reserve("a", false); !ok {
			t.Fatalf("try %d after a refund was refused", i+1)
		}
	}
	// A client left alone for an hour is forgotten.
	now = now.Add(time.Hour)
	for i := 0; i < clientFreeTries; i++ {
		if _, _, ok := l.reserve("a", false); !ok {
			t.Fatalf("try %d after an hour was refused", i+1)
		}
	}
}

func TestLimiterGlobal(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := newLimiter(func() time.Time { return now })
	for i := 0; i < globalFreeTries; i++ {
		if _, _, ok := l.reserve(fmt.Sprintf("client-%d", i), false); !ok {
			t.Fatalf("try %d was refused", i+1)
		}
	}
	// 30 failures in the hour: everyone, even a new client, gets one try per 10 s.
	if _, wait, ok := l.reserve("newcomer", false); ok || wait != globalRetryAfter {
		t.Errorf("31st: ok %t, wait %v", ok, wait)
	}
	now = now.Add(globalRetryAfter)
	if _, _, ok := l.reserve("newcomer", false); !ok {
		t.Error("no try after the global wait")
	}
	if _, _, ok := l.reserve("newcomer 2", false); ok {
		t.Error("two global tries in one wait")
	}
	// The window slides: an hour later it is open.
	now = now.Add(globalWindow)
	if _, _, ok := l.reserve("late", false); !ok {
		t.Error("still limited after the window")
	}
}

func TestLimiterMapIsCapped(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := newLimiter(func() time.Time { return now })
	for i := 0; i < limiterMaxClients; i++ {
		l.clients[fmt.Sprint(i)] = &clientTries{fails: 1, last: now.Add(time.Duration(i) * time.Millisecond)}
	}
	if _, _, ok := l.reserve("new", false); !ok {
		t.Fatal("refused")
	}
	if n := len(l.clients); n != limiterMaxClients {
		t.Errorf("%d clients held, the cap is %d", n, limiterMaxClients)
	}
	if _, ok := l.clients["0"]; ok {
		t.Error("the client that tried longest ago was kept")
	}
	// Entries older than an hour go when the map is full.
	now = now.Add(2 * time.Hour)
	if _, _, ok := l.reserve("newer", false); !ok {
		t.Fatal("refused")
	}
	if n := len(l.clients); n > 2 {
		t.Errorf("%d clients held after expiry", n)
	}
}

func TestLimiterLocalIsNotHeldByTheGlobalWindow(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := newLimiter(func() time.Time { return now })
	for i := 0; i < globalFreeTries; i++ {
		if _, _, ok := l.reserve(fmt.Sprintf("client-%d", i), false); !ok {
			t.Fatalf("try %d was refused", i+1)
		}
	}
	if _, _, ok := l.reserve("far away", false); ok {
		t.Fatal("the global window did not hold a remote client")
	}
	if _, _, ok := l.reserve("local", true); !ok {
		t.Error("a local try waited for the global window")
	}
	// Local tries do not fill the window, but are limited by their own bucket.
	for i := 1; i < clientFreeTries; i++ {
		if _, _, ok := l.reserve("local", true); !ok {
			t.Fatalf("local try %d was refused", i+1)
		}
	}
	if _, _, ok := l.reserve("local", true); ok {
		t.Error("a local client had more than its own tries")
	}
	if n := len(l.globalFails); n != globalFreeTries {
		t.Errorf("%d failures in the global window, want %d", n, globalFreeTries)
	}
}

// A local try that turns out right must not give back a remote failure that
// happens to carry the same time: a coarse clock (Windows) makes that common.
func TestLimiterRefundOfLocalTryKeepsRemoteFailures(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := newLimiter(func() time.Time { return now })
	for i := 0; i < globalFreeTries; i++ {
		if _, _, ok := l.reserve(fmt.Sprintf("client-%d", i), false); !ok {
			t.Fatalf("try %d was refused", i+1)
		}
	}
	tk, _, ok := l.reserve("local", true)
	if !ok {
		t.Fatal("a local try was refused")
	}
	l.refund(tk)
	if n := len(l.globalFails); n != globalFreeTries {
		t.Errorf("%d failures in the global window after a local refund, want %d", n, globalFreeTries)
	}
}
