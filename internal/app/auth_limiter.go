package app

import (
	"net/netip"
	"sync"
	"time"
)

// The limits on guesses at a password or a setup code.
const (
	clientFreeTries   = 5                // failures one client may make at full speed
	clientRetryAfter  = 30 * time.Second // then one try per this long
	globalFreeTries   = 30               // failures from everyone in globalWindow
	globalRetryAfter  = 10 * time.Second // then one try per this long, for everyone
	globalWindow      = time.Hour
	limiterMaxClients = 10000
	limiterExpiry     = time.Hour
)

// limiter slows guessing. A try is reserved before the password is hashed, and
// is given back only when the guess was right, so a burst of parallel requests
// cannot get more tries than a slow sequence of them.
type limiter struct {
	mu      sync.Mutex
	now     func() time.Time
	clients map[string]*clientTries
	// globalFails are the times of the failures in the window, oldest first.
	globalFails []time.Time
	lastGlobal  time.Time
}

type clientTries struct {
	fails int
	last  time.Time // of the latest try that was let through
}

// ticket is a reserved try.
type ticket struct {
	key   string
	at    time.Time
	alone bool // took no place in the global window
}

func newLimiter(now func() time.Time) *limiter {
	return &limiter{now: now, clients: map[string]*clientTries{}}
}

// reserve takes a try for key, or says how long to wait for the next one. A try
// that stands alone (see Auth.limitKey) is held to its own bucket only: it
// neither waits for the global window nor counts in it, so guesses spread over
// many addresses cannot lock out the owner at the machine, or in a browser that
// has logged in before.
//
// shortcut: someone who can send requests from this machine is limited per
// client only, not globally; add a global limit for them if that ever matters.
// The first login of a new browser still waits in the global window during an
// attack.
func (l *limiter) reserve(key string, alone bool) (t ticket, retryAfter time.Duration, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.expire(now)

	c := l.clients[key]
	if c != nil && now.Sub(c.last) >= limiterExpiry {
		delete(l.clients, key)
		c = nil
	}
	if c != nil && c.fails >= clientFreeTries {
		if wait := clientRetryAfter - now.Sub(c.last); wait > 0 {
			return ticket{}, wait, false
		}
	}
	if !alone && len(l.globalFails) >= globalFreeTries {
		if wait := globalRetryAfter - now.Sub(l.lastGlobal); wait > 0 {
			return ticket{}, wait, false
		}
	}
	if c == nil {
		l.makeRoom()
		c = &clientTries{}
		l.clients[key] = c
	}
	c.fails++
	c.last = now
	if !alone {
		l.globalFails = append(l.globalFails, now)
		l.lastGlobal = now
	}
	return ticket{key: key, at: now, alone: alone}, 0, true
}

// refund gives back a try that turned out to be right, and forgets the
// client's earlier failures.
func (l *limiter) refund(t ticket) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.clients, t.key)
	if t.alone {
		return
	}
	for i := len(l.globalFails) - 1; i >= 0; i-- {
		if l.globalFails[i].Equal(t.at) {
			l.globalFails = append(l.globalFails[:i], l.globalFails[i+1:]...)
			break
		}
	}
}

// expire drops what is older than its window.
func (l *limiter) expire(now time.Time) {
	for len(l.globalFails) > 0 && now.Sub(l.globalFails[0]) >= globalWindow {
		l.globalFails = l.globalFails[1:]
	}
	if len(l.clients) < limiterMaxClients {
		return
	}
	for key, c := range l.clients {
		if now.Sub(c.last) >= limiterExpiry {
			delete(l.clients, key)
		}
	}
}

// makeRoom keeps the map to its cap by dropping the client that tried longest
// ago. A flood of new addresses can make an attacker forgotten this way, which
// is what the global limit is there for.
func (l *limiter) makeRoom() {
	if len(l.clients) < limiterMaxClients {
		return
	}
	var oldest string
	var oldestAt time.Time
	for key, c := range l.clients {
		if oldest == "" || c.last.Before(oldestAt) {
			oldest, oldestAt = key, c.last
		}
	}
	delete(l.clients, oldest)
}

// clientKey is the address a client is limited by: an IPv4 address as it is, and
// an IPv6 address as its /64, which one subscriber can use all of.
func clientKey(addr netip.Addr) string {
	addr = addr.Unmap().WithZone("")
	if addr.Is6() {
		prefix, err := addr.Prefix(64)
		if err == nil {
			return prefix.String()
		}
	}
	return addr.String()
}
