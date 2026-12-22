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
		if _, _, ok := l.reserve("a"); !ok {
			t.Fatalf("try %d was refused", i+1)
		}
	}
	if _, wait, ok := l.reserve("a"); ok || wait != clientRetryAfter {
		t.Errorf("sixth try: ok %t, wait %v", ok, wait)
	}
	now = now.Add(10 * time.Second)
	if _, wait, ok := l.reserve("a"); ok || wait != 20*time.Second {
		t.Errorf("after 10 s: ok %t, wait %v", ok, wait)
	}
	// Another client is not held back.
	if _, _, ok := l.reserve("b"); !ok {
		t.Error("another client was refused")
	}
	now = now.Add(20 * time.Second)
	try, _, ok := l.reserve("a")
	if !ok {
		t.Fatal("no try after the wait")
	}
	// Used again at once: one try per wait, not a new burst.
	if _, _, ok := l.reserve("a"); ok {
		t.Error("two tries in one wait")
	}
	// A right guess gives the client its tries back.
	l.refund(try)
	for i := 0; i < clientFreeTries; i++ {
		if _, _, ok := l.reserve("a"); !ok {
			t.Fatalf("try %d after a refund was refused", i+1)
		}
	}
	// A client left alone for an hour is forgotten.
	now = now.Add(time.Hour)
	for i := 0; i < clientFreeTries; i++ {
		if _, _, ok := l.reserve("a"); !ok {
			t.Fatalf("try %d after an hour was refused", i+1)
		}
	}
}

func TestLimiterGlobal(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := newLimiter(func() time.Time { return now })
	for i := 0; i < globalFreeTries; i++ {
		if _, _, ok := l.reserve(fmt.Sprintf("client-%d", i)); !ok {
			t.Fatalf("try %d was refused", i+1)
		}
	}
	// 30 failures in the hour: everyone, even a new client, gets one try per 10 s.
	if _, wait, ok := l.reserve("newcomer"); ok || wait != globalRetryAfter {
		t.Errorf("31st: ok %t, wait %v", ok, wait)
	}
	now = now.Add(globalRetryAfter)
	if _, _, ok := l.reserve("newcomer"); !ok {
		t.Error("no try after the global wait")
	}
	if _, _, ok := l.reserve("newcomer 2"); ok {
		t.Error("two global tries in one wait")
	}
	// The window slides: an hour later it is open.
	now = now.Add(globalWindow)
	if _, _, ok := l.reserve("late"); !ok {
		t.Error("still limited after the window")
	}
}

func TestLimiterMapIsCapped(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := newLimiter(func() time.Time { return now })
	for i := 0; i < limiterMaxClients; i++ {
		l.clients[fmt.Sprint(i)] = &clientTries{fails: 1, last: now.Add(time.Duration(i) * time.Millisecond)}
	}
	if _, _, ok := l.reserve("new"); !ok {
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
	if _, _, ok := l.reserve("newer"); !ok {
		t.Fatal("refused")
	}
	if n := len(l.clients); n > 2 {
		t.Errorf("%d clients held after expiry", n)
	}
}
