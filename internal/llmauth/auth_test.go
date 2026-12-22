package llmauth_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
)

func authorize(t *testing.T, a llmauth.Authorizer) (http.Header, error) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	err = a.Authorize(context.Background(), req, nil)
	return req.Header, err
}

func TestKeyHeaders(t *testing.T) {
	for header, want := range map[llmauth.Header]string{
		llmauth.Bearer: "Bearer made-up", llmauth.APIKey: "made-up", llmauth.XAPIKey: "made-up", llmauth.XGoogAPIKey: "made-up",
	} {
		h, err := authorize(t, llmauth.New(header, llmauth.Key("made-up")))
		if err != nil || h.Get(string(header)) != want || len(h) != 1 {
			t.Errorf("%s: %v %v", header, h, err)
		}
	}
	if h, err := authorize(t, llmauth.None{}); err != nil || len(h) != 0 {
		t.Errorf("none: %v %v", h, err)
	}
}

func TestFileTokenIsReadAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	a := llmauth.New(llmauth.Bearer, llmauth.File(path))
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, token := range []string{"first", "other"} {
		write(token + "\r\n")
		h, err := authorize(t, a)
		if err != nil || h.Get("Authorization") != "Bearer "+token {
			t.Errorf("%q %v", h.Get("Authorization"), err)
		}
	}
}

// No error names the contents or the path, which may be a key pasted in the
// wrong setting.
func TestFileTokenErrors(t *testing.T) {
	dir := t.TempDir()
	for name, contents := range map[string]string{
		"empty":   " \n",
		"huge":    strings.Repeat("CANARY", 20_000),
		"two":     "CANARY\nCANARY",
		"control": "CANARY\x00",
	} {
		path := filepath.Join(dir, "CANARY-"+name)
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		h, err := authorize(t, llmauth.New(llmauth.Bearer, llmauth.File(path)))
		if err == nil || strings.Contains(err.Error(), "CANARY") || len(h) != 0 {
			t.Errorf("%s: %v %v", name, h, err)
		}
	}
	for name, path := range map[string]string{"missing": filepath.Join(dir, "CANARY-none"), "a folder": dir} {
		_, err := authorize(t, llmauth.New(llmauth.Bearer, llmauth.File(path)))
		if err == nil || strings.Contains(err.Error(), "CANARY") || strings.Contains(err.Error(), dir) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// clock is a time a test moves on.
type clock struct {
	lock sync.Mutex
	at   time.Time
}

func (c *clock) now() time.Time {
	c.lock.Lock()
	defer c.lock.Unlock()
	return c.at
}

func (c *clock) add(d time.Duration) {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.at = c.at.Add(d)
}

// fetcher counts its calls and fails while broken is set.
type fetcher struct {
	calls  atomic.Int32
	broken atomic.Bool
	life   time.Duration
}

func (f *fetcher) fetch(context.Context) (string, time.Duration, error) {
	n := f.calls.Add(1)
	if f.broken.Load() {
		return "", 0, errors.New("no token today")
	}
	return "token" + string(rune('0'+n)), f.life, nil
}

func cached(life time.Duration) (*llmauth.Cached, *fetcher, *clock) {
	f, c := &fetcher{life: life}, &clock{at: time.Unix(1000, 0)}
	tokens := llmauth.NewCached(f.fetch)
	tokens.Now = c.now
	return tokens, f, c
}

func want(t *testing.T, c *llmauth.Cached, token string) {
	t.Helper()
	got, err := c.Token(context.Background())
	if err != nil || got != token {
		t.Errorf("token %q %v, want %q", got, err, token)
	}
}

func TestCachedRefreshesEarly(t *testing.T) {
	tokens, f, c := cached(time.Hour)
	want(t, tokens, "token1")
	c.add(50 * time.Minute)
	want(t, tokens, "token1")
	// Within the margin, before it runs out.
	c.add(6 * time.Minute)
	want(t, tokens, "token2")
	if f.calls.Load() != 2 {
		t.Errorf("%d calls", f.calls.Load())
	}
}

func TestCachedShortLifeIsStillCached(t *testing.T) {
	tokens, _, c := cached(time.Minute)
	want(t, tokens, "token1")
	c.add(20 * time.Second)
	want(t, tokens, "token1")
}

func TestCachedKeepsAValidTokenWhenRefreshFails(t *testing.T) {
	tokens, f, c := cached(time.Hour)
	want(t, tokens, "token1")
	f.broken.Store(true)
	c.add(56 * time.Minute)
	want(t, tokens, "token1")
	// Backing off: not asked again at once.
	want(t, tokens, "token1")
	if f.calls.Load() != 2 {
		t.Errorf("%d calls", f.calls.Load())
	}
	c.add(10 * time.Minute)
	if got, err := tokens.Token(context.Background()); err == nil {
		t.Errorf("an expired token %q", got)
	}
}

func TestCachedBacksOffAfterAFailure(t *testing.T) {
	tokens, f, c := cached(time.Hour)
	f.broken.Store(true)
	for range 3 {
		if _, err := tokens.Token(context.Background()); err == nil {
			t.Fatal("no error")
		}
	}
	if f.calls.Load() != 1 {
		t.Errorf("%d calls", f.calls.Load())
	}
	c.add(2 * time.Second)
	f.broken.Store(false)
	want(t, tokens, "token2")
}

func TestCachedInvalidate(t *testing.T) {
	tokens, _, _ := cached(time.Hour)
	want(t, tokens, "token1")
	tokens.Invalidate()
	want(t, tokens, "token2")
}

// Callers share one fetch, and each stops waiting when its context ends
// without stopping the fetch for the others.
func TestCachedSingleFlight(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	tokens := llmauth.NewCached(func(ctx context.Context) (string, time.Duration, error) {
		calls.Add(1)
		select {
		case <-release:
			return "shared", time.Hour, nil
		case <-ctx.Done():
			return "", 0, ctx.Err()
		}
	})
	impatient, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tokens.Token(impatient); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { want(t, tokens, "shared") })
	}
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Errorf("%d calls", calls.Load())
	}
}
