package main

import (
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

// pending tells whether a send failed in a way worth trying again later.
func pending(err error) bool {
	var p *pendingError
	return errors.As(err, &p)
}

// noRetryWait makes retries immediate for one test.
func noRetryWait(t *testing.T) {
	t.Helper()
	old := retryDelays
	retryDelays = [len(old)]time.Duration{}
	t.Cleanup(func() { retryDelays = old })
}

func TestRetryTiming(t *testing.T) {
	for name, c := range map[string]struct {
		retryAfter time.Duration
		calls      int
		min, max   time.Duration
	}{
		"backoff":             {0, 4, 14 * time.Second, 28 * time.Second},
		"Retry-After":         {20 * time.Second, 2, 20 * time.Second, 20 * time.Second},
		"Retry-After too far": {time.Hour, 1, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start, calls, last := time.Now(), 0, time.Now()
				err := sendWithRetry(false, nil, func() error {
					if calls > 0 && time.Since(last) < c.retryAfter {
						t.Errorf("retried after %s", time.Since(last))
					}
					calls, last = calls+1, time.Now()
					return &statusError{code: http.StatusTooManyRequests, retryAfter: c.retryAfter}
				})
				if waited := time.Since(start); calls != c.calls || waited < c.min || waited > c.max {
					t.Errorf("%d calls over %s", calls, waited)
				}
				if !pending(err) {
					t.Errorf("error = %v, want one to try again later", err)
				}
			})
		})
	}
}

func TestRetryStopsOnShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stop := useShutdownContext(t)
		go func() {
			time.Sleep(time.Second)
			stop()
		}()
		start := time.Now()
		err := sendWithRetry(false, nil, func() error { return &statusError{code: http.StatusTooManyRequests} })
		if time.Since(start) != time.Second || !pending(err) {
			t.Errorf("returned after %s with %v", time.Since(start), err)
		}
	})
}

// sendSteps builds a step for each receiver that talks to url.
func sendSteps(t *testing.T, url string) map[string]ReceiverStep {
	t.Helper()
	useNewRelicAt(t, url)
	return map[string]ReceiverStep{
		"webhook":   {Webhook: WebHookReceiver{URL: url, Method: "POST", PayloadGoTemplate: "x"}},
		"discord":   {Discord: DiscordReceiver{URL: url}},
		"mastodon":  {Mastodon: MastodonReceiver{Server: url, AccessToken: "made-up", PostGoTemplate: "x"}},
		"new relic": {NewRelic: NewRelicReceiver{APIKey: "made-up"}},
	}
}

func TestWhichFailuresAreRetried(t *testing.T) {
	noRetryWait(t)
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
	} {
		f := newFakeServer(t)
		f.respond = func(w http.ResponseWriter, _ *http.Request) {
			if c.status == 0 {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte("{}"))
		}
		err := sendSteps(t, f.URL)[c.receiver].Send(newStore(), Delivery{Message: receivedMessage()})
		if err == nil || pending(err) != (c.requests > 1) {
			t.Errorf("%s %d: error = %v", c.receiver, c.status, err)
		}
		if got := len(f.all()); got != c.requests {
			t.Errorf("%s %d: %d requests, want %d", c.receiver, c.status, got, c.requests)
		}
	}
}

func TestRetrySucceeds(t *testing.T) {
	noRetryWait(t)
	for _, receiver := range []string{"webhook", "discord", "mastodon", "new relic"} {
		f := newFakeServer(t)
		f.respond = func(w http.ResponseWriter, _ *http.Request) {
			if len(f.all()) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = w.Write([]byte("{}"))
		}
		if err := sendSteps(t, f.URL)[receiver].Send(newStore(), Delivery{Message: receivedMessage()}); err != nil || len(f.all()) != 2 {
			t.Errorf("%s: %d requests, error %v", receiver, len(f.all()), err)
		}
	}
}

// A server that cannot be reached got nothing, so every receiver tries again.
func TestUnreachableServerIsRetried(t *testing.T) {
	noRetryWait(t)
	for receiver, step := range sendSteps(t, downURL(t)) {
		if err := step.Send(newStore(), Delivery{Message: receivedMessage()}); !pending(err) {
			t.Errorf("%s: error = %v", receiver, err)
		}
	}
}

func TestRetryAfterHeader(t *testing.T) {
	for value, want := range map[string]time.Duration{
		"": 0, "soon": 0, "-1": 0, "1.5": 1500 * time.Millisecond,
		time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat): 0,
	} {
		if got := retryAfterHeader(http.Header{"Retry-After": {value}}); got != want {
			t.Errorf("%q = %s, want %s", value, got, want)
		}
	}
	later := time.Now().Add(time.Minute).UTC().Format(http.TimeFormat)
	if got := retryAfterHeader(http.Header{"Retry-After": {later}}); got < 50*time.Second || got > time.Minute {
		t.Errorf("a date a minute away = %s", got)
	}
}
