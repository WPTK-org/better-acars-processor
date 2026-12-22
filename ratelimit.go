package main

import (
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
)

// The longest a lookup waits for its turn. One that would wait longer is left
// out, so that a busy minute does not hold up the messages.
const maxTurnWait = time.Second

var errRateLimited = errors.New("over the rate limit")

// How long a service that failed or hung is left alone, so that it does not
// hold up every message.
const brokenBlock = time.Minute

// quietRateLimit drops the error of a lookup left out to stay within a limit,
// which is expected and only worth a debug line.
func quietRateLimit(who string, err error) error {
	if errors.Is(err, errRateLimited) {
		log.Debug(Aside("%s: %s, skipping", who, err))
		return nil
	}
	return err
}

// limiter paces the requests to one service.
type limiter struct {
	lock sync.Mutex
	// The service, as the log may show it.
	name string
	// When the next request may go, and until when the service wants none.
	next, blocked time.Time
	// The start of the day being counted, and the requests made in it.
	day  time.Time
	used int
	// Whether the day's limit has been said to be reached.
	spent bool
	now   func() time.Time
	sleep func(time.Duration)
}

type limiterKey struct{ service string }

func newLimiter() *limiter {
	return &limiter{now: time.Now, sleep: func(d time.Duration) {
		select {
		case <-shutdownContext.Done():
		case <-time.After(d):
		}
	}}
}

// limiterFor is the limiter of the service at base.
func limiterFor(s *store, base string) *limiter {
	return keep(s, limiterKey{base}, func() *limiter {
		l := newLimiter()
		l.name = safeURL(base)
		return l
	})
}

// wait returns when a request may be made, keeping interval between requests
// and at most perDay of them in 24 hours (0 is no limit). It returns
// errRateLimited instead of waiting longer than maxTurnWait.
func (l *limiter) wait(interval time.Duration, perDay int) error {
	l.lock.Lock()
	now := l.now()
	if now.Sub(l.day) >= 24*time.Hour {
		l.day, l.used, l.spent = now, 0, false
	}
	if perDay > 0 && l.used >= perDay {
		if !l.spent {
			log.Warn(Attention("%s: the %d requests for a day are used up, not asking it again until %s", l.name, perDay, l.day.Add(24*time.Hour).Format(time.RFC3339)))
		}
		l.spent = true
		l.lock.Unlock()
		return errRateLimited
	}
	turn := l.next
	if turn.Before(now) {
		turn = now
	}
	if now.Before(l.blocked) || turn.Sub(now) > maxTurnWait {
		l.lock.Unlock()
		return errRateLimited
	}
	l.next, l.used = turn.Add(interval), l.used+1
	l.lock.Unlock()
	l.sleep(turn.Sub(now))
	// Another request may have been told to stay away while this one waited.
	l.lock.Lock()
	defer l.lock.Unlock()
	if l.now().Before(l.blocked) {
		l.used = max(l.used-1, 0)
		return errRateLimited
	}
	return nil
}

// block leaves the service alone for d, and tells whether it was not already.
func (l *limiter) block(d time.Duration) bool {
	l.lock.Lock()
	defer l.lock.Unlock()
	now := l.now()
	began := !now.Before(l.blocked)
	if until := now.Add(d); until.After(l.blocked) {
		l.blocked = until
	}
	return began
}

// failed leaves a service alone after a reply that says to, or none in time.
func (l *limiter) failed(err error) {
	var status *statusError
	if !errors.As(err, &status) {
		var network net.Error
		// Stopping the program is not the service's fault.
		if errors.As(err, &network) && network.Timeout() && shutdownContext.Err() == nil {
			l.block(brokenBlock)
		}
		return
	}
	switch {
	case status.code == http.StatusTooManyRequests:
		l.block(max(status.retryAfter, time.Minute))
	// Asking again soon can get an address banned.
	case status.code == http.StatusUnauthorized || status.code == http.StatusForbidden:
		if l.block(10 * time.Minute) {
			log.Warn(Attention("%s: refused with status %d, not asking it again for 10 minutes: check the key", l.name, status.code))
		}
	case status.code >= http.StatusInternalServerError:
		l.block(max(status.retryAfter, brokenBlock))
	}
}
