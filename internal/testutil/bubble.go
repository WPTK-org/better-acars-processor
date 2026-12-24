package testutil

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/dlclark/regexp2/v2"
)

// Bubble runs f with a clock of its own, which jumps to the next event when all
// that f started is waiting: a wait of a day takes no time, and one that is a
// moment too long is seen on any machine. See testing/synctest for what a test may
// not do in it. The clock stands still while anything waits for a real connection:
// a server that is to be slow is one from NewBubbleServer, and a real one is
// started outside f. The counters and source states are reset after it, as they have
// its times.
func Bubble(t *testing.T, f func(t *testing.T)) {
	t.Helper()
	// The decoder's regular expressions share a clock, which sleeps in a loop until
	// no match needs it. Started inside it would never end, so it is started here
	// and kept going.
	re := regexp2.MustCompile("a", regexp2.None)
	re.MatchTimeout = time.Hour
	if ok, err := re.MatchString("a"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	t.Cleanup(app.ResetRunCounters)
	synctest.Test(t, f)
}

// NewBubbleServer is NewFakeServer without a network, for a Bubble. The program's
// own clients reach it at its URL, and nothing else.
func NewBubbleServer(t *testing.T) *FakeServer {
	t.Helper()
	f := newFakeServer(func(h http.Handler) *httptest.Server { return httptest.NewTestServer(t, h) })
	// Also gives it its URL.
	client := f.Client()
	old := http.DefaultTransport
	http.DefaultTransport = RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if address := r.URL.Scheme + "://" + r.URL.Host; address != f.URL {
			return nil, fmt.Errorf("tests must not reach the internet, tried %s", address)
		}
		return client.Transport.RoundTrip(r)
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	return f
}
