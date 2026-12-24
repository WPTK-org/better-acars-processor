package receivers_test

import (
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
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

// service is a made-up web service in the time of a synctest bubble. Each
// request gets what answer returns.
func service(t *testing.T, answer func(r *http.Request) (status int, err error)) {
	t.Helper()
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		status, err := answer(r)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
	})
}

// The ways a service can be away.
var (
	refuses = func(*http.Request) (int, error) {
		return 0, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	}
	// A host behind a firewall that swallows the dial.
	swallows = func(*http.Request) (int, error) {
		time.Sleep(core.DialTimeout)
		return 0, &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
	}
	// A host on the same network that is switched off.
	noRoute = func(*http.Request) (int, error) {
		time.Sleep(3 * time.Second)
		return 0, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("no route to host")}
	}
	// A server that takes the connection and never answers.
	hangs  = func(r *http.Request) (int, error) { <-r.Context().Done(); return 0, r.Context().Err() }
	resets = func(*http.Request) (int, error) {
		return 0, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
	}
	works = func(*http.Request) (int, error) { return http.StatusOK, nil }
	says  = func(status int) func(*http.Request) (int, error) {
		return func(*http.Request) (int, error) { return status, nil }
	}
)

// One worker calls the receivers one after another. With 19 messages a minute
// and a queue for 1000, a receiver that takes 15 seconds to fail at every
// message had the queue full in about 75 minutes, and then messages for the
// working ones were dropped.
func TestDeadReceiverDoesNotFillTheQueue(t *testing.T) {
	const every, messages = time.Minute / 19, 100 * 19
	flaps := func(up, down time.Duration, away func(*http.Request) (int, error)) func(*http.Request) (int, error) {
		return func(r *http.Request) (int, error) {
			if time.Duration(time.Now().UnixNano())%(up+down) < up {
				return works(r)
			}
			return away(r)
		}
	}
	for name, away := range map[string]func(*http.Request) (int, error){
		"refuses": refuses, "swallows the dial": swallows, "switched off": noRoute, "never answers": hangs,
		"flaps, refusing": flaps(20*time.Second, 40*time.Second, refuses),
		"flaps, silent":   flaps(20*time.Second, 40*time.Second, hangs),
	} {
		for kind, dead := range map[string]receivers.ReceiverStep{
			"webhook": {Webhook: receivers.WebHookReceiver{URL: "http://dead.invalid", PayloadGoTemplate: "x"}},
			"Discord": {Discord: receivers.DiscordReceiver{URL: "http://dead.invalid/api/webhooks/1/x"}},
		} {
			t.Run(name+", "+kind, func(t *testing.T) {
				testutil.UseConfig(t, config.Config{})
				synctest.Test(t, func(t *testing.T) {
					testutil.UseShutdownContext(t)
					arrived := 0
					service(t, func(r *http.Request) (int, error) {
						if r.URL.Host == "dead.invalid" {
							return away(r)
						}
						arrived++
						return works(r)
					})
					s := core.NewStore()
					other := receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: "http://works.invalid", PayloadGoTemplate: "x"}}
					start, longest := time.Now(), 0
					for i := range messages {
						due := start.Add(time.Duration(i) * every)
						time.Sleep(time.Until(due))
						longest = max(longest, int(time.Since(due)/every))
						_ = dead.Send(s, core.Delivery{Message: testutil.TextMessage("MADE UP"), Step: 1})
						if err := other.Send(s, core.Delivery{Message: testutil.TextMessage("MADE UP"), Step: 2}); err != nil {
							t.Fatal(err)
						}
					}
					if longest > 50 {
						t.Errorf("up to %d messages waited", longest)
					}
					if arrived != messages {
						t.Errorf("the working receiver got %d of %d", arrived, messages)
					}
				})
			})
		}
	}
}

// After a try that took long to fail, a receiver is left alone for a minute.
// Then one message tries it. Only a send that worked or an answer from the
// service ends that.
func TestSlowReceiverIsLeftAloneForAMinute(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	synctest.Test(t, func(t *testing.T) {
		testutil.UseShutdownContext(t)
		tries, answer := 0, works
		service(t, func(r *http.Request) (int, error) { tries++; return answer(r) })
		s := core.NewStore()
		hook := receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: "http://made-up.invalid", PayloadGoTemplate: "x"}}
		for i, c := range []struct {
			after   time.Duration
			answer  func(*http.Request) (int, error)
			tries   int
			pending bool // to be sent at the next start
			took    time.Duration
		}{
			// It may have arrived, so it is not sent again.
			{0, hangs, 1, false, core.HTTPTimeout},
			// Nothing was sent.
			{0, hangs, 0, true, 0},
			{59 * time.Second, hangs, 0, true, 0},
			{time.Second, hangs, 1, false, core.HTTPTimeout},
			{59 * time.Second, works, 0, true, 0},
			// It is back, and the first message after the minute gets through.
			{time.Second, works, 1, false, 0},
			{0, works, 1, false, 0},
			// With one try for each message while it refuses at once. A lost
			// connection does not say that it is back.
			{0, swallows, 4, true, -1},
			{time.Minute, refuses, 1, true, 0},
			{0, refuses, 1, true, 0},
			{0, resets, 1, false, 0},
			{0, refuses, 1, true, 0},
			// An answer does, if only to refuse the message.
			{0, says(http.StatusBadRequest), 1, false, 0},
			{0, refuses, 4, true, -1},
		} {
			time.Sleep(c.after)
			tries, answer = 0, c.answer
			start := time.Now()
			row, err := tracedSend(s, hook, "")
			took := time.Since(start)
			if tries != c.tries || testutil.Pending(err) != c.pending || (c.took >= 0 && took != c.took) {
				t.Errorf("send %d: %d tries over %s, error %v, want %d over %s", i, tries, took, err, c.tries, c.took)
			}
			if c.tries == 0 && (row.Result != core.ResultFailed || len(row.Tries) != 1 || !strings.Contains(row.Tries[0].Error, "left alone")) {
				t.Errorf("send %d: the trace does not say why there was no try: %s, %+v", i, row.Result, row.Tries)
			}
		}
	})
}

// What the kill switch stops is not sent later, also when the receiver was
// being left alone.
func TestKillSwitchWhileLeftAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stop")
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{PublicKillSwitchFile: path}})
	synctest.Test(t, func(t *testing.T) {
		testutil.UseShutdownContext(t)
		service(t, hangs)
		s := core.NewStore()
		hook := receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{
			PublicPosting: core.PublicPosting{Public: true, AllowUnredactedPublic: true}, URL: "http://made-up.invalid", PayloadGoTemplate: "x",
		}}
		if _, err := tracedSend(s, hook, ""); err == nil {
			t.Fatal("the send did not fail")
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if row, err := tracedSend(s, hook, ""); err != nil || row.Result != core.ResultKilled {
			t.Errorf("%s, error %v", row.Result, err)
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
