package core

import (
	"errors"
	"maps"
	"net/http"
	"sync"
	"time"
)

// Far more aircraft than a day brings, so this only bounds memory.
const CacheSize = 10000

// How long the reply to a position lookup is used again. tar1090 is near and
// refreshes every second.
const (
	PositionLifetime = 30 * time.Second
	Tar1090Lifetime  = time.Second
	// That a service does not see an aircraft. Longer, as asking costs part of
	// a day's limit, but one that has just taken off should be found soon.
	UnseenLifetime = 5 * time.Minute
)

// ErrNothing is what a lookup's read returns for a reply that reads well and
// holds nothing.
var ErrNothing = errors.New("nothing found")

type cached[V any] struct {
	value   V
	expires time.Time
}

// TTLCache keeps values in memory until they expire.
type TTLCache[V any] struct {
	lock    sync.Mutex
	Entries map[string]cached[V]
	Now     func() time.Time
}

func NewTTLCache[V any]() *TTLCache[V] {
	return &TTLCache[V]{Entries: map[string]cached[V]{}, Now: time.Now}
}

func (c *TTLCache[V]) Get(key string) (V, bool) {
	c.lock.Lock()
	defer c.lock.Unlock()
	entry, ok := c.Entries[key]
	if !ok || !c.Now().Before(entry.expires) {
		var none V
		return none, false
	}
	return entry.value, true
}

func (c *TTLCache[V]) Put(key string, value V, lifetime time.Duration) {
	c.lock.Lock()
	defer c.lock.Unlock()
	if len(c.Entries) >= CacheSize {
		now := c.Now()
		maps.DeleteFunc(c.Entries, func(_ string, entry cached[V]) bool { return !now.Before(entry.expires) })
		// Nothing had expired: start again.
		if len(c.Entries) >= CacheSize {
			clear(c.Entries)
		}
	}
	c.Entries[key] = cached[V]{value, c.Now().Add(lifetime)}
}

// Each service has its own cache, so that one asked often does not push out
// what another's answers, which are kept for longer.
type ReplyKey struct{ Host string }

// Lookup is one GET of a service that is asked about aircraft.
type Lookup struct {
	Req *http.Request
	// How long a reply is used again. 0 keeps none, not even one that says
	// nothing or a 404.
	Lifetime time.Duration
	// Set when a 404 says the service does not know what was asked about. That
	// is then remembered this long and gives an empty reply.
	MissingLifetime time.Duration
	// How long a reply is kept that read says holds nothing.
	NothingLifetime time.Duration
	// Gate is asked before a request is really made; an error stops it.
	Gate func() error
	// Header is shown the headers of every reply that was really received.
	Header func(http.Header)
}

// Get returns the reply to l, from the cache if it can, once read has taken it.
// Errors, and replies read refuses, are not kept.
// shortcut: workers asking about the same new aircraft at once each send a
// request.
func (l Lookup) Get(s *Store, read func([]byte) error) ([]byte, error) {
	cache := Keep(s, ReplyKey{l.Req.URL.Host}, NewTTLCache[[]byte])
	key := l.Req.URL.String()
	if body, ok := cache.Get(key); ok {
		if err := read(body); !errors.Is(err, ErrNothing) {
			return body, err
		}
		return body, nil
	}
	if l.Gate != nil {
		if err := l.Gate(); err != nil {
			return nil, err
		}
	}
	keepFor := func(body []byte, lifetime time.Duration) {
		if l.Lifetime > 0 {
			cache.Put(key, body, lifetime)
		}
	}
	body, header, err := DoRequest(l.Req, ReplyLimit)
	if l.Header != nil && header != nil {
		l.Header(header)
	}
	lifetime := l.Lifetime
	var status *StatusError
	if l.MissingLifetime > 0 && errors.As(err, &status) && status.Code == http.StatusNotFound {
		keepFor([]byte{}, l.MissingLifetime)
		return []byte{}, nil
	}
	if err == nil {
		if err = read(body); errors.Is(err, ErrNothing) {
			err, lifetime = nil, l.NothingLifetime
		}
	}
	if err != nil {
		return nil, err
	}
	keepFor(body, lifetime)
	return body, nil
}
