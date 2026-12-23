package llmauth

import (
	"context"
	"sync"
	"time"
)

const (
	// A token is fetched again this long before it runs out, or at half its
	// life when that is shorter.
	refreshMargin = 5 * time.Minute
	// The longest one fetch may take.
	fetchTimeout = 30 * time.Second
	// The wait after a failed fetch, doubled with each one that follows.
	firstBackoff = time.Second
	maxBackoff   = time.Minute
)

// Fetch gets a new token and how long it lasts from now, such as the expires_in
// of an OAuth reply. A lifetime is measured on this machine's clock, so a
// service whose clock differs does no harm. Its errors are shown to the user:
// they must not repeat a secret or a reply's body.
type Fetch func(ctx context.Context) (token string, lifetime time.Duration, err error)

// Cached is a token that is kept until shortly before it runs out. One fetch
// runs at a time, whoever asks. A token that is still good is used at once,
// while the next one is fetched in the background.
type Cached struct {
	// Tests replace it.
	Now   func() time.Time
	fetch Fetch

	lock            sync.Mutex
	token           string
	refresh, expiry time.Time
	flight          *flight
	// Every fetch under way, the ones Reset let go of too.
	flights map[*flight]struct{}
	// The last failure, and no fetch before retry.
	err     error
	retry   time.Time
	backoff time.Duration
	// When a refused token was last dropped.
	dropped time.Time
}

type flight struct {
	done  chan struct{}
	token string
	err   error
}

// NewCached keeps the tokens fetch gets.
func NewCached(fetch Fetch) *Cached { return &Cached{Now: time.Now, fetch: fetch} }

// Token is the kept token, or a new one. It waits no longer than ctx allows,
// and not at all while the kept token has not run out.
func (c *Cached) Token(ctx context.Context) (string, error) {
	c.lock.Lock()
	now := c.Now()
	valid := c.token != "" && now.Before(c.expiry)
	switch {
	case c.token != "" && now.Before(c.refresh), valid && now.Before(c.retry):
		defer c.lock.Unlock()
		return c.token, nil
	case now.Before(c.retry):
		defer c.lock.Unlock()
		return "", c.err
	}
	f := c.flight
	if f == nil {
		f = &flight{done: make(chan struct{})}
		c.flight = f
		if c.flights == nil {
			c.flights = map[*flight]struct{}{}
		}
		c.flights[f] = struct{}{}
		// Not ended by the caller's context: others may be waiting for it, and
		// the caller may not wait at all.
		go c.run(context.WithoutCancel(ctx), f)
	}
	if valid {
		defer c.lock.Unlock()
		return c.token, nil
	}
	c.lock.Unlock()

	select {
	case <-f.done:
		if f.err != nil {
			return "", f.err
		}
		return f.token, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c *Cached) run(ctx context.Context, f *flight) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	start := c.Now()
	token, lifetime, err := c.fetch(ctx)
	f.token, f.err = token, err

	c.lock.Lock()
	defer c.lock.Unlock()
	defer close(f.done)
	delete(c.flights, f)
	if c.flight != f {
		// Reset since: what it got is for those already waiting.
		return
	}
	c.flight = nil
	if err != nil {
		c.backoff = min(max(2*c.backoff, firstBackoff), maxBackoff)
		c.err, c.retry = err, c.Now().Add(c.backoff)
		return
	}
	c.err, c.retry, c.backoff = nil, time.Time{}, 0
	c.token = token
	c.expiry = start.Add(lifetime)
	c.refresh = c.expiry.Add(-min(refreshMargin, lifetime/2))
}

// Reset drops the token and the last failure, for a source that changed.
func (c *Cached) Reset() {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.token, c.err, c.retry, c.backoff, c.flight = "", nil, time.Time{}, 0, nil
}

// Wait waits, as long as ctx allows, for the fetches under way.
func (c *Cached) Wait(ctx context.Context) {
	c.lock.Lock()
	var running []*flight
	for f := range c.flights {
		running = append(running, f)
	}
	c.lock.Unlock()
	for _, f := range running {
		select {
		case <-f.done:
		case <-ctx.Done():
			return
		}
	}
}

// Invalidate drops the token the service refused, so that the next call fetches
// one. Nothing is done if another has taken its place since, and at most one is
// dropped in maxBackoff: a service that refuses every token is not one to fetch
// a token for on every call.
func (c *Cached) Invalidate(refused string) {
	c.lock.Lock()
	defer c.lock.Unlock()
	if refused == "" || refused != c.token || c.Now().Before(c.dropped.Add(maxBackoff)) {
		return
	}
	c.token, c.dropped = "", c.Now()
}
