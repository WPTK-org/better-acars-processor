package core_test

import (
	"math"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestRetryTiming(t *testing.T) {
	for name, c := range map[string]struct {
		retryAfter time.Duration
		calls      int
		min, max   time.Duration
	}{
		"backoff":             {0, 4, 14 * time.Second, 28 * time.Second},
		"Retry-After":         {20 * time.Second, 4, time.Minute, time.Minute},
		"the rest of a limit": {35 * time.Second, 2, 35 * time.Second, 35 * time.Second},
		"a whole minute":      {time.Minute, 2, time.Minute, time.Minute},
		"Retry-After too far": {time.Minute + time.Second, 1, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start, calls, last := time.Now(), 0, time.Now()
				err := core.SendWithRetry(false, false, nil, func() error {
					if calls > 0 && time.Since(last) < c.retryAfter {
						t.Errorf("retried after %s", time.Since(last))
					}
					calls, last = calls+1, time.Now()
					return &core.StatusError{Code: http.StatusTooManyRequests, RetryAfter: c.retryAfter}
				})
				if waited := time.Since(start); calls != c.calls || waited < c.min || waited > c.max {
					t.Errorf("%d calls over %s", calls, waited)
				}
				if !testutil.Pending(err) {
					t.Errorf("error = %v, want one to try again later", err)
				}
			})
		})
	}
}

// The waits a service asks for have a limit of their own. A wait of any length
// after one of ours is weighed by itself, so none can wrap round to a wait
// without end.
func TestRetryAfterOnALaterTry(t *testing.T) {
	for _, after := range []time.Duration{time.Hour, math.MaxInt64} {
		synctest.Test(t, func(t *testing.T) {
			start, calls := time.Now(), 0
			err := core.SendWithRetry(false, false, nil, func() error {
				if calls++; calls == 1 {
					return &core.StatusError{Code: http.StatusTooManyRequests}
				}
				return &core.StatusError{Code: http.StatusTooManyRequests, RetryAfter: after}
			})
			if waited := time.Since(start); calls != 2 || waited > core.RetryDelays[0] || !testutil.Pending(err) {
				t.Errorf("%s: %d calls over %s, error %v", after, calls, waited, err)
			}
		})
	}
}

func TestRetryStopsOnShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stop := testutil.UseShutdownContext(t)
		go func() {
			time.Sleep(time.Second)
			stop()
		}()
		start := time.Now()
		err := core.SendWithRetry(false, false, nil, func() error { return &core.StatusError{Code: http.StatusTooManyRequests} })
		if time.Since(start) != time.Second || !testutil.Pending(err) {
			t.Errorf("returned after %s with %v", time.Since(start), err)
		}
	})
}

// sendSteps builds a step for each receiver that talks to url.
func sendSteps(t *testing.T, url string) map[string]receivers.ReceiverStep {
	t.Helper()
	testutil.UseNewRelicAt(t, url)
	return map[string]receivers.ReceiverStep{
		"webhook":   {Webhook: receivers.WebHookReceiver{URL: url, Method: "POST", PayloadGoTemplate: "x"}},
		"discord":   {Discord: receivers.DiscordReceiver{URL: url}},
		"mastodon":  {Mastodon: receivers.MastodonReceiver{Server: url, AccessToken: "made-up", PostGoTemplate: "x"}},
		"new relic": {NewRelic: receivers.NewRelicReceiver{APIKey: "made-up"}},
		"matrix":    {Matrix: receivers.MatrixReceiver{Homeserver: url, AccessToken: "made-up", RoomID: "!a:b"}},
		"bluesky":   {Bluesky: receivers.BlueskyReceiver{Service: url, Identifier: "made-up", AppPassword: "made-up"}},
		"apprise":   {Apprise: receivers.AppriseReceiver{URL: url, ConfigKey: "made-up"}},
	}
}

func TestWhichFailuresAreRetried(t *testing.T) {
	testutil.NoRetryWait(t)
	for _, c := range []struct {
		receiver string
		status   int
		requests int
	}{
		{"webhook", 429, 4}, {"discord", 429, 4}, {"mastodon", 429, 4}, {"new relic", 429, 4},
		{"webhook", 503, 1}, {"discord", 503, 4}, {"mastodon", 503, 1}, {"new relic", 503, 1},
		{"webhook", 400, 1}, {"discord", 400, 1}, {"mastodon", 401, 1}, {"new relic", 403, 1},
		// The connection is closed after the request was read.
		{"webhook", 0, 1}, {"discord", 0, 4}, {"mastodon", 0, 1}, {"new relic", 0, 1},
		// Matrix drops a copy, so that it may be sent again whatever happened.
		{"matrix", 429, 4}, {"matrix", 503, 4}, {"matrix", 403, 1}, {"matrix", 0, 4},
		{"bluesky", 429, 4}, {"bluesky", 503, 1}, {"bluesky", 400, 1}, {"bluesky", 0, 1},
		{"apprise", 429, 4}, {"apprise", 503, 1}, {"apprise", 400, 1}, {"apprise", 0, 1},
	} {
		f := testutil.NewFakeServer(t)
		logins := 0
		f.Respond = func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "createSession") {
				logins++
				_, _ = w.Write([]byte(`{"accessJwt":"a","refreshJwt":"r","did":"did:plc:made-up"}`))
				return
			}
			if c.status == 0 {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte("{}"))
		}
		err := sendSteps(t, f.URL)[c.receiver].Send(core.NewStore(), core.Delivery{Message: testutil.ReceivedMessage()})
		if err == nil || testutil.Pending(err) != (c.requests > 1) {
			t.Errorf("%s %d: error = %v", c.receiver, c.status, err)
		}
		if got := len(f.All()) - logins; got != c.requests || logins > 1 {
			t.Errorf("%s %d: %d requests, want %d, and %d logins", c.receiver, c.status, got, c.requests, logins)
		}
	}
}

func TestRetrySucceeds(t *testing.T) {
	testutil.NoRetryWait(t)
	for _, receiver := range []string{"webhook", "discord", "mastodon", "new relic"} {
		f := testutil.NewFakeServer(t)
		f.Respond = func(w http.ResponseWriter, _ *http.Request) {
			if len(f.All()) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = w.Write([]byte("{}"))
		}
		if err := sendSteps(t, f.URL)[receiver].Send(core.NewStore(), core.Delivery{Message: testutil.ReceivedMessage()}); err != nil || len(f.All()) != 2 {
			t.Errorf("%s: %d requests, error %v", receiver, len(f.All()), err)
		}
	}
}

// A server that cannot be reached got nothing, so every receiver tries again.
func TestUnreachableServerIsRetried(t *testing.T) {
	testutil.NoRetryWait(t)
	for receiver, step := range sendSteps(t, testutil.DownURL(t)) {
		if err := step.Send(core.NewStore(), core.Delivery{Message: testutil.ReceivedMessage()}); !testutil.Pending(err) {
			t.Errorf("%s: error = %v", receiver, err)
		}
	}
}

func TestRetryAfterHeader(t *testing.T) {
	for value, want := range map[string]time.Duration{
		"": 0, "soon": 0, "-1": 0, "1.5": 1500 * time.Millisecond,
		time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat): 0,
		// Longer than a day is a mistake, such as a point in time for a delay.
		"86400": 24 * time.Hour, "31536000": 24 * time.Hour, "9223372036": 24 * time.Hour, "1e300": 24 * time.Hour,
		"inf": 24 * time.Hour, "nan": 0,
		time.Now().AddDate(1, 0, 0).UTC().Format(http.TimeFormat): 24 * time.Hour,
	} {
		if got := core.RetryAfterHeader(http.Header{"Retry-After": {value}}); got != want {
			t.Errorf("%q = %s, want %s", value, got, want)
		}
	}
	later := time.Now().Add(time.Minute).UTC().Format(http.TimeFormat)
	if got := core.RetryAfterHeader(http.Header{"Retry-After": {later}}); got < 50*time.Second || got > time.Minute {
		t.Errorf("a date a minute away = %s", got)
	}
	for value, want := range map[string]time.Duration{"120000": 2 * time.Minute, "31536000000": 24 * time.Hour} {
		if got := core.HeaderWait(http.Header{"Retry-After-Ms": {value}}, "Retry-After-Ms", time.Millisecond); got != want {
			t.Errorf("%q milliseconds = %s, want %s", value, got, want)
		}
	}
}
