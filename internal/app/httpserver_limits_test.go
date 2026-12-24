package app_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
)

// pipeListener is a listener whose connections are net.Pipes, so that the clock
// of a synctest bubble runs while they wait.
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *pipeListener) Close() error   { l.once.Do(func() { close(l.closed) }); return nil }
func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 15580} }

// servePipes runs the program's web server on such a listener, and returns what
// opens a connection to it.
func servePipes(t *testing.T, handler http.Handler) (dial func() net.Conn) {
	l := &pipeListener{conns: make(chan net.Conn), closed: make(chan struct{})}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); app.ServeHTTP(ctx, l, handler) }()
	t.Cleanup(func() { stop(); <-done })
	return func() net.Conn {
		client, server := net.Pipe()
		l.conns <- server
		t.Cleanup(func() { _ = client.Close() })
		return client
	}
}

// A request whose body never comes is ended, whether or not its handler reads it.
func TestStalledBodyIsEnded(t *testing.T) {
	for name, read := range map[string]bool{"a route that reads the body": true, "a route that does not": false} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := servePipes(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					if read {
						_, _ = io.ReadAll(r.Body)
					}
				}))()
				start := time.Now()
				if _, err := io.WriteString(c, "POST /api/login HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\n"); err != nil {
					t.Fatal(err)
				}
				_ = c.SetReadDeadline(time.Now().Add(24 * time.Hour))
				_, _ = io.Copy(io.Discard, c)
				if held := time.Since(start); held > time.Minute {
					t.Errorf("the connection was held for %s", held)
				}
			})
		})
	}
}

// A body that is complete within the limit is answered. One that is not is
// refused before anything is changed, where the change would be made and its
// answer lost.
func TestSlowBody(t *testing.T) {
	for _, tc := range []struct {
		slow    time.Duration
		changed bool
	}{{5 * time.Second, true}, {12 * time.Second, false}} {
		t.Run(tc.slow.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				changed := false
				c := servePipes(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if _, err := io.ReadAll(r.Body); err != nil {
						return
					}
					changed = true
					w.WriteHeader(http.StatusNoContent)
				}))()
				_, _ = io.WriteString(c, "POST /x HTTP/1.1\r\nHost: x\r\nContent-Length: 2\r\n\r\n{")
				time.Sleep(tc.slow) // the bubble's clock
				_ = c.SetDeadline(time.Now().Add(time.Hour))
				_, _ = io.WriteString(c, "}")
				line, _ := bufio.NewReader(c).ReadString('\n')
				synctest.Wait()
				if changed != tc.changed {
					t.Errorf("the change was made: %v, want %v", changed, tc.changed)
				}
				if tc.changed && line != "HTTP/1.1 204 No Content\r\n" {
					t.Errorf("answer %q", line)
				}
			})
		})
	}
}

// A stream that sets its own write deadlines, as /api/events does, is not cut by
// the limits of a request.
func TestStreamOutlivesTheLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := servePipes(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			control := http.NewResponseController(w)
			for i := range 720 {
				_ = control.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if _, err := fmt.Fprintf(w, "data: %d\n\n", i); err != nil || control.Flush() != nil {
					return
				}
				select {
				case <-r.Context().Done():
					return
				case <-time.After(5 * time.Second):
				}
			}
		}))()
		start := time.Now()
		_, _ = io.WriteString(c, "GET /api/events HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
		n, _ := io.Copy(io.Discard, c)
		if took := time.Since(start); took < time.Hour {
			t.Errorf("the stream ended after %s and %d bytes", took, n)
		}
	})
}
