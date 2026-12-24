package core

import (
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"time"

	log "github.com/sirupsen/logrus"
)

// Most time a send waits because the service asks it to, all its tries together.
const askedMost = time.Minute

// The waits before the three retries, 28 seconds in all. Each is shortened by
// up to half, so that workers that failed together do not try again together.
// Tests replace them.
var RetryDelays = [3]time.Duration{4 * time.Second, 8 * time.Second, 16 * time.Second}

// PendingError is a failed send worth trying again later.
type PendingError struct{ Err error }

func (e *PendingError) Error() string { return e.Err.Error() }
func (e *PendingError) Unwrap() error { return e.Err }

// SendWithRetry calls send, and again while it fails in a way that is worth
// it and the service does not ask for too long a wait. If it still does at the
// end, or the program is stopping or stop is closed, the error is a
// *pendingError. stop may be nil.
// once is for a receiver known to be out of reach: one try, and no wait.
func SendWithRetry(repeatable, once bool, stop <-chan struct{}, send func() error) error {
	asked := askedMost
	for attempt := 0; ; attempt++ {
		err := send()
		after, retry := ShouldRetry(err, repeatable)
		if !retry {
			return err
		}
		if once || attempt == len(RetryDelays) {
			return &PendingError{err}
		}
		wait := RetryDelays[attempt]
		if wait > 0 {
			wait -= rand.N(wait / 2) //nolint:gosec // jitter needs no secrecy
		}
		if after > wait {
			if after > asked {
				return &PendingError{err}
			}
			asked -= after
			wait = after
		}
		log.Debug(Aside("send failed, trying again in %s: %s", wait, err))
		select {
		case <-Shutdown().Done():
			return &PendingError{err}
		case <-stop:
			return &PendingError{err}
		case <-time.After(wait):
		}
	}
}

// ShouldRetry says whether a failed send may be repeated, and how long the
// server asked to wait. A send that may have arrived is only repeated when
// repeatable, which the receiver's kind decides.
func ShouldRetry(err error, repeatable bool) (after time.Duration, retry bool) {
	var limited *RetriableError
	var status *StatusError
	var operation *net.OpError
	var network net.Error
	switch {
	case err == nil:
		return 0, false
	// The same address is refused every time.
	case errors.Is(err, ErrBlockedAddress):
		return 0, false
	case errors.As(err, &limited):
		return limited.RetryAfter, true
	case errors.As(err, &status):
		return status.RetryAfter, status.Code == http.StatusTooManyRequests || repeatable && status.Code >= 500
	// Nothing was sent.
	case errors.As(err, &operation) && (operation.Op == "dial" || operation.Op == "proxyconnect"):
		return 0, true
	}
	return 0, repeatable && (errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF))
}

// RetryAfterHeader reads the Retry-After header, in seconds or as a date, 0 if
// there is none.
func RetryAfterHeader(h http.Header) time.Duration {
	if seconds := HeaderWait(h, "Retry-After", time.Second); seconds > 0 {
		return seconds
	}
	date, err := http.ParseTime(h.Get("Retry-After"))
	if err != nil {
		return 0
	}
	return min(max(time.Until(date), 0), headerWaitMost)
}

// BaseTransport is what httpClient sends with.
func BaseTransport() http.RoundTripper {
	if HTTPClient.Transport != nil {
		return HTTPClient.Transport
	}
	return http.DefaultTransport
}

// RefuseRateLimits turns a 429 into an error, for a library that would retry it
// on its own without reading Retry-After.
type RefuseRateLimits struct{}

func (RefuseRateLimits) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := BaseTransport().RoundTrip(req)
	if err == nil {
		NoteReplyStatus(req.Context(), resp.StatusCode)
	}
	if err != nil || resp.StatusCode != http.StatusTooManyRequests {
		return resp, err
	}
	_ = resp.Body.Close()
	return nil, &StatusError{req.Method, ShownHost(req.URL), resp.StatusCode, RetryAfterHeader(resp.Header)}
}

// TryOf describes one attempt to send that began at start and ended with err.
// Text that came from a service is cut and cleaned.
func TryOf(start time.Time, status int, err error) Try {
	try := Try{At: start, Ms: float64(time.Since(start).Microseconds()) / 1000, OK: err == nil, Status: status}
	if err == nil {
		return try
	}
	var limited *RetriableError
	var code *StatusError
	switch {
	case errors.As(err, &code):
		try.Status, try.RetryAfter = code.Code, code.RetryAfter.Seconds()
	case errors.As(err, &limited):
		try.RetryAfter = limited.RetryAfter.Seconds()
	}
	try.Error = CleanRemoteText(err.Error())
	try.Cause = CauseOf(err)
	return try
}
