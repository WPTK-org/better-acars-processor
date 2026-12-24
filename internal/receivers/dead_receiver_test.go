package receivers_test

import (
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Receivers are called one after another in the only worker, so one that cannot
// be reached is waited for once, not for every message. The first send that
// works ends that, and each step keeps its own count.
func TestDeadReceiverIsWaitedForOnce(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	synctest.Test(t, func(t *testing.T) {
		down, asked := false, 0
		old := http.DefaultTransport
		t.Cleanup(func() { http.DefaultTransport = old })
		http.DefaultTransport = testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
			asked++
			if down {
				return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
		})
		s := core.NewStore()
		hook := receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: "http://made-up.invalid", PayloadGoTemplate: "x"}}
		for i, c := range []struct {
			step  int
			down  bool
			tries int
		}{
			{1, true, 4}, {1, true, 1}, {1, true, 1},
			{2, true, 4}, {2, true, 1},
			{1, false, 1}, {1, true, 4}, {1, true, 1},
		} {
			down, asked = c.down, 0
			start := time.Now()
			err := hook.Send(s, core.Delivery{Message: testutil.TextMessage("MADE UP"), Step: c.step})
			if testutil.Pending(err) != c.down || (err != nil) != c.down {
				t.Errorf("send %d: error %v", i, err)
			}
			if waited := time.Since(start); asked != c.tries || (waited > 0) != (c.tries > 1) {
				t.Errorf("send %d: %d tries over %s, want %d", i, asked, waited, c.tries)
			}
		}
	})
}

// The connection to a broker is made in the background, so a send does not wait
// for one that has just failed.
func TestMQTTSendDoesNotWaitForADeadBroker(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	s := core.NewStore()
	t.Cleanup(s.Close)
	m := receivers.MQTTReceiver{Broker: "mqtt://" + strings.TrimPrefix(testutil.DownURL(t), "http://")}
	// A closed port takes about two seconds to say so on Windows.
	for i, most := range []time.Duration{8 * time.Second, time.Second, time.Second} {
		start := time.Now()
		err := testutil.Send(m, s, testutil.ReceivedMessage())
		if err == nil || !strings.Contains(err.Error(), "refused") {
			t.Errorf("send %d: error %v, want why the broker cannot be reached", i, err)
		}
		if took := time.Since(start); took > most {
			t.Errorf("send %d took %s", i, took)
		}
	}
}
