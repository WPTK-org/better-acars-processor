package main

import (
	"errors"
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
)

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
		clear(c.entries)
	}
	c.entries[key] = cached[V]{value, c.now().Add(lifetime)}
}

type replyKey struct{}

// lookup is one GET of a service that is asked about aircraft.
type lookup struct {
	req      *http.Request
	lifetime time.Duration
	// Set when a 404 says the service does not know what was asked about. That
	// is then remembered this long and gives an empty reply.
	missingLifetime time.Duration
	// gate is asked before a request is really made; an error stops it.
	gate func() error
}

// get returns the reply to l, from the cache if it can. Errors are not kept.
// shortcut: workers asking about the same new aircraft at once each send a
// request.
func (l lookup) get(s *store) ([]byte, error) {
	cache := keep(s, replyKey{}, newTTLCache[[]byte])
	key := l.req.URL.String()
	if body, ok := cache.get(key); ok {
		return body, nil
	}
	if l.gate != nil {
		if err := l.gate(); err != nil {
			return nil, err
		}
	}
	body, _, err := doRequest(l.req, replyLimit)
	lifetime := l.lifetime
	var status *statusError
	if l.missingLifetime > 0 && errors.As(err, &status) && status.code == http.StatusNotFound {
		body, err, lifetime = []byte{}, nil, l.missingLifetime
	}
	if err != nil {
		return nil, err
	}
	cache.put(key, body, lifetime)
	return body, nil
}
