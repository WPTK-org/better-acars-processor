package app_test

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// waitForHashes returns once n passwords have been hashed, or are being hashed.
func (e *authEnv) waitForHashes(n int64) {
	e.t.Helper()
	for deadline := time.Now().Add(time.Minute); e.a.Hashes() < n; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			e.t.Fatalf("%d passwords hashed, want %d", e.a.Hashes(), n)
		}
	}
}

// Whoever knows the old password is out once the owner has changed it, also with
// a request that was sent while the new one was being hashed.
func TestOldPasswordDuringAChange(t *testing.T) {
	e := newAuthEnv(t)
	e.a.SetIterations(1_000_000) // so that the hash of the new password lasts long enough to be met
	owner := e.setUp()
	base := e.a.Hashes()
	var all sync.WaitGroup
	var change, login, second *httptest.ResponseRecorder
	var confirmed bool
	all.Go(func() {
		change = e.do("POST", "/api/password", asJSON(map[string]string{"current": goodPassword, "new": "another long password"}), withCookie(owner))
	})
	e.waitForHashes(base + 2) // the current password is checked, the new one is being hashed
	all.Go(func() { login = e.login(goodPassword, from("203.0.113.5:1")) })
	all.Go(func() {
		second = e.do("POST", "/api/password", asJSON(map[string]string{"current": goodPassword, "new": "a third long password"}), withCookie(owner), from("203.0.113.6:1"))
	})
	all.Go(func() {
		r := httptest.NewRequest("POST", "http://bap.test/api/draft/ops", nil)
		r.RemoteAddr = "203.0.113.7:1"
		confirmed = e.a.Confirm(httptest.NewRecorder(), r, goodPassword)
	})
	all.Wait()

	wantStatus(t, change, http.StatusNoContent)
	if login.Code != http.StatusUnauthorized {
		t.Errorf("a login with the old password: %d, want 401", login.Code)
		if e.state(withCookie(sessionCookie(t, login))) == "in" {
			t.Error("a session made with the old password outlives the change")
		}
	}
	if second.Code != http.StatusUnauthorized {
		t.Errorf("a second change with the old password: %d, want 401", second.Code)
	}
	if confirmed {
		t.Error("the old password confirmed a request")
	}
	if w := e.login("another long password", from("192.0.2.200:1")); w.Code != http.StatusNoContent {
		t.Errorf("the owner's new password: %d, want 204", w.Code)
	}
}

// Two right logins while the stored cost is raised: the first one stores a new
// entry, and the second is right all the same.
func TestTwoLoginsWhileTheCostIsRaised(t *testing.T) {
	e := newAuthEnv(t)
	e.a.SetIterations(300_000)
	e.setUp()
	e = e.reopen()
	e.a.SetIterations(600_000)
	base := e.a.Hashes()
	var all sync.WaitGroup
	var first, second int
	all.Go(func() { first = e.login(goodPassword, from("192.0.2.1:1")).Code })
	e.waitForHashes(base + 1)
	all.Go(func() { second = e.login(goodPassword, from("192.0.2.2:1")).Code })
	all.Wait()
	if first != http.StatusNoContent || second != http.StatusNoContent {
		t.Errorf("two logins with the right password: %d and %d, want 204", first, second)
	}
	// One check and one new entry for the first, one check for the second.
	if n := e.a.Hashes() - base; n != 3 {
		t.Errorf("%d hashes for the two logins, want 3", n)
	}
}
