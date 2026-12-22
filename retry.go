package main

import (
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"time"

	log "github.com/sirupsen/logrus"
)

// Most time a send waits between its tries, all together.
const retryBudget = 30 * time.Second

// The waits before the three retries. Each is shortened by up to half, so that
// workers that failed together do not try again together. Tests replace them.
var retryDelays = [3]time.Duration{4 * time.Second, 8 * time.Second, 16 * time.Second}

// pendingError is a failed send worth trying again later.
type pendingError struct{ err error }

func (e *pendingError) Error() string { return e.err.Error() }
func (e *pendingError) Unwrap() error { return e.err }

// sendWithRetry calls send, and again while it fails in a way that is worth
// it, within the retry budget. If it still does at the end, or the program is
// stopping or stop is closed, the error is a *pendingError. stop may be nil.
func sendWithRetry(repeatable bool, stop <-chan struct{}, send func() error) error {
	var waited time.Duration
	for attempt := 0; ; attempt++ {
		err := send()
		after, retry := shouldRetry(err, repeatable)
		if !retry {
			return err
		}
		if attempt == len(retryDelays) {
			return &pendingError{err}
		}
		wait := retryDelays[attempt]
		if wait > 0 {
			wait -= rand.N(wait / 2) //nolint:gosec // jitter needs no secrecy
		}
		wait = max(wait, after)
		if waited+wait > retryBudget {
			return &pendingError{err}
		}
		waited += wait
		log.Debug(Aside("send failed, trying again in %s: %s", wait, err))
		select {
		case <-shutdownContext.Done():
			return &pendingError{err}
		case <-stop:
			return &pendingError{err}
		case <-time.After(wait):
		}
	}
}

// shouldRetry says whether a failed send may be repeated, and how long the
// server asked to wait. A send that may have arrived is only repeated when
// repeatable, which the receiver's kind decides.
func shouldRetry(err error, repeatable bool) (after time.Duration, retry bool) {
	var limited *RetriableError
	var status *statusError
	var operation *net.OpError
	var network net.Error
	switch {
	case err == nil:
		return 0, false
	// The same address is refused every time.
	case errors.Is(err, errBlockedAddress):
		return 0, false
	case errors.As(err, &limited):
		return limited.RetryAfter, true
	case errors.As(err, &status):
		return status.retryAfter, status.code == http.StatusTooManyRequests || repeatable && status.code >= 500
	// Nothing was sent.
	case errors.As(err, &operation) && (operation.Op == "dial" || operation.Op == "proxyconnect"):
		return 0, true
	}
	return 0, repeatable && (errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF))
}

// retryAfterHeader reads the Retry-After header, in seconds or as a date, 0 if
// there is none.
func retryAfterHeader(h http.Header) time.Duration {
	if seconds := headerSeconds(h, "Retry-After"); seconds > 0 {
		return seconds
	}
	date, err := http.ParseTime(h.Get("Retry-After"))
	if err != nil {
		return 0
	}
	return max(time.Until(date), 0)
}

// baseTransport is what httpClient sends with.
func baseTransport() http.RoundTripper {
	if httpClient.Transport != nil {
		return httpClient.Transport
	}
	return http.DefaultTransport
}

// refuseRateLimits turns a 429 into an error, for a library that would retry it
// on its own without reading Retry-After.
type refuseRateLimits struct{}

func (refuseRateLimits) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := baseTransport().RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusTooManyRequests {
		return resp, err
	}
	_ = resp.Body.Close()
	return nil, &statusError{req.Method, req.URL.Host, resp.StatusCode, retryAfterHeader(resp.Header)}
}
