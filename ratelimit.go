package main

import (
	"errors"
	"net/http"
	"sync"
	"time"
)

// The longest a lookup waits for its turn. One that would wait longer is left
// out, so that a busy minute does not hold up the messages.
const maxTurnWait = time.Second

var errRateLimited = errors.New("over the rate limit")

// limiter paces the requests to one service.
type limiter struct {
	lock sync.Mutex
	// When the next request may go, and until when the service wants none.
	next, blocked time.Time
	// The start of the day being counted, and the requests made in it.
	day   time.Time
	used  int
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

// wait returns when a request may be made, keeping interval between requests
// and at most perDay of them in 24 hours (0 is no limit). It returns
// errRateLimited instead of waiting longer than maxTurnWait.
func (l *limiter) wait(interval time.Duration, perDay int) error {
	l.lock.Lock()
	now := l.now()
	if now.Sub(l.day) >= 24*time.Hour {
		l.day, l.used = now, 0
	}
	turn := l.next
	if turn.Before(now) {
		turn = now
	}
	if now.Before(l.blocked) || turn.Sub(now) > maxTurnWait || perDay > 0 && l.used >= perDay {
		l.lock.Unlock()
		return errRateLimited
	}
	l.next, l.used = turn.Add(interval), l.used+1
	l.lock.Unlock()
	l.sleep(turn.Sub(now))
	return nil
}

func (l *limiter) block(d time.Duration) {
	l.lock.Lock()
	defer l.lock.Unlock()
	l.blocked = l.now().Add(d)
}

// failed leaves a service alone after a reply that says to.
func (l *limiter) failed(err error) {
	var status *statusError
	if !errors.As(err, &status) {
		return
	}
	switch status.code {
	case http.StatusTooManyRequests:
		l.block(max(status.retryAfter, time.Minute))
	// Asking again soon can get an address banned.
	case http.StatusUnauthorized, http.StatusForbidden:
		l.block(10 * time.Minute)
	}
}
