package core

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

var ErrRateLimited = errors.New("over the rate limit")

// How long a service that failed or hung is left alone, so that it does not
// hold up every message.
const brokenBlock = time.Minute

// QuietRateLimit drops the error of a lookup left out to stay within a limit,
// which is expected and only worth a debug line.
func QuietRateLimit(who string, err error) error {
	if errors.Is(err, ErrRateLimited) {
		log.Debug(Aside("%s: %s, skipping", who, err))
		return nil
	}
	return err
}

// Limiter paces the requests to one service.
type Limiter struct {
	lock sync.Mutex
	// The service, as the log may show it.
	Name string
	// When the next request may go, and until when the service wants none.
	next, blocked time.Time
	// The start of the day being counted, and the requests made in it.
	day  time.Time
	used int
	// Whether the day's limit has been said to be reached.
	spent bool
	Now   func() time.Time
	Sleep func(time.Duration)
}

type limiterKey struct{ service string }

func newLimiter() *Limiter {
	return &Limiter{Now: time.Now, Sleep: func(d time.Duration) {
		select {
		case <-Shutdown().Done():
		case <-time.After(d):
		}
	}}
}

// LimiterFor is the limiter of the service at base.
func LimiterFor(s *Store, base string) *Limiter {
	return Keep(s, limiterKey{base}, func() *Limiter {
		l := newLimiter()
		l.Name = safeURL(base)
		return l
	})
}

// Wait returns when a request may be made, keeping interval between requests
// and at most perDay of them in 24 hours (0 is no limit). It returns
// errRateLimited instead of waiting longer than maxTurnWait.
func (l *Limiter) Wait(interval time.Duration, perDay int) error {
	l.lock.Lock()
	now := l.Now()
	if now.Sub(l.day) >= 24*time.Hour {
		l.day, l.used, l.spent = now, 0, false
	}
	if perDay > 0 && l.used >= perDay {
		if !l.spent {
			log.Warn(Attention("%s: the %d requests for a day are used up, not asking it again until %s", l.Name, perDay, l.day.Add(24*time.Hour).Format(time.RFC3339)))
		}
		l.spent = true
		l.lock.Unlock()
		return ErrRateLimited
	}
	turn := l.next
	if turn.Before(now) {
		turn = now
	}
	if now.Before(l.blocked) || turn.Sub(now) > maxTurnWait {
		l.lock.Unlock()
		return ErrRateLimited
	}
	l.next, l.used = turn.Add(interval), l.used+1
	l.lock.Unlock()
	l.Sleep(turn.Sub(now))
	// Another request may have been told to stay away while this one waited.
	l.lock.Lock()
	defer l.lock.Unlock()
	if l.Now().Before(l.blocked) {
		l.used = max(l.used-1, 0)
		return ErrRateLimited
	}
	return nil
}

// Block leaves the service alone for d, and tells whether it was not already.
func (l *Limiter) Block(d time.Duration) bool {
	l.lock.Lock()
	defer l.lock.Unlock()
	now := l.Now()
	began := !now.Before(l.blocked)
	if until := now.Add(d); until.After(l.blocked) {
		l.blocked = until
	}
	return began
}

// Failed leaves a service alone after a reply that says to, or none in time.
func (l *Limiter) Failed(err error) {
	var status *StatusError
	if !errors.As(err, &status) {
		var network net.Error
		// Stopping the program is not the service's fault.
		if errors.As(err, &network) && network.Timeout() && Shutdown().Err() == nil {
			l.Block(brokenBlock)
		}
		return
	}
	switch {
	case status.Code == http.StatusTooManyRequests:
		l.Block(max(status.RetryAfter, time.Minute))
	// Asking again soon can get an address banned.
	case status.Code == http.StatusUnauthorized || status.Code == http.StatusForbidden:
		if l.Block(10 * time.Minute) {
			log.Warn(Attention("%s: refused with status %d, not asking it again for 10 minutes: check the key, if it takes one", l.Name, status.Code))
		}
	case status.Code >= http.StatusInternalServerError:
		l.Block(max(status.RetryAfter, brokenBlock))
	}
}
