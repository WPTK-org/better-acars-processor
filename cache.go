package main

import (
	"errors"
	"maps"
	"net/http"
	"sync"
	"time"
)

// Far more aircraft than a day brings, so this only bounds memory.
const cacheSize = 10000

// How long the reply to a position lookup is used again. tar1090 is near and
// refreshes every second.
const (
	positionLifetime = 30 * time.Second
	tar1090Lifetime  = time.Second
	// That a service does not see an aircraft. Longer, as asking costs part of
	// a day's limit, but one that has just taken off should be found soon.
	unseenLifetime = 5 * time.Minute
)

// errNothing is what a lookup's read returns for a reply that reads well and
// holds nothing.
var errNothing = errors.New("nothing found")

type cached[V any] struct {
	value   V
	expires time.Time
}

// ttlCache keeps values in memory until they expire.
type ttlCache[V any] struct {
	lock    sync.Mutex
	entries map[string]cached[V]
	now     func() time.Time
}

func newTTLCache[V any]() *ttlCache[V] {
	return &ttlCache[V]{entries: map[string]cached[V]{}, now: time.Now}
}

func (c *ttlCache[V]) get(key string) (V, bool) {
	c.lock.Lock()
	defer c.lock.Unlock()
	entry, ok := c.entries[key]
	if !ok || !c.now().Before(entry.expires) {
		var none V
		return none, false
	}
	return entry.value, true
}

func (c *ttlCache[V]) put(key string, value V, lifetime time.Duration) {
	c.lock.Lock()
	defer c.lock.Unlock()
	if len(c.entries) >= cacheSize {
		now := c.now()
		maps.DeleteFunc(c.entries, func(_ string, entry cached[V]) bool { return !now.Before(entry.expires) })
		// Nothing had expired: start again.
		if len(c.entries) >= cacheSize {
			clear(c.entries)
		}
	}
	c.entries[key] = cached[V]{value, c.now().Add(lifetime)}
}

// Each service has its own cache, so that one asked often does not push out
// what another's answers, which are kept for longer.
type replyKey struct{ host string }

// lookup is one GET of a service that is asked about aircraft.
type lookup struct {
	req *http.Request
	// How long a reply is used again. 0 keeps none, not even one that says
	// nothing or a 404.
	lifetime time.Duration
	// Set when a 404 says the service does not know what was asked about. That
	// is then remembered this long and gives an empty reply.
	missingLifetime time.Duration
	// How long a reply is kept that read says holds nothing.
	nothingLifetime time.Duration
	// gate is asked before a request is really made; an error stops it.
	gate func() error
	// header is shown the headers of every reply that was really received.
	header func(http.Header)
}

// get returns the reply to l, from the cache if it can, once read has taken it.
// Errors, and replies read refuses, are not kept.
// shortcut: workers asking about the same new aircraft at once each send a
// request.
func (l lookup) get(s *store, read func([]byte) error) ([]byte, error) {
	cache := keep(s, replyKey{l.req.URL.Host}, newTTLCache[[]byte])
	key := l.req.URL.String()
	if body, ok := cache.get(key); ok {
		if err := read(body); !errors.Is(err, errNothing) {
			return body, err
		}
		return body, nil
	}
	if l.gate != nil {
		if err := l.gate(); err != nil {
			return nil, err
		}
	}
	keepFor := func(body []byte, lifetime time.Duration) {
		if l.lifetime > 0 {
			cache.put(key, body, lifetime)
		}
	}
	body, header, err := doRequest(l.req, replyLimit)
	if l.header != nil && header != nil {
		l.header(header)
	}
	lifetime := l.lifetime
	var status *statusError
	if l.missingLifetime > 0 && errors.As(err, &status) && status.code == http.StatusNotFound {
		keepFor([]byte{}, l.missingLifetime)
		return []byte{}, nil
	}
	if err == nil {
		if err = read(body); errors.Is(err, errNothing) {
			err, lifetime = nil, l.nothingLifetime
		}
	}
	if err != nil {
		return nil, err
	}
	keepFor(body, lifetime)
	return body, nil
}
