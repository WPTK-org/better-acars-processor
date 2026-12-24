package app_test

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// askForEvents opens a stream of events on a connection of the test's own.
func askForEvents(t *testing.T, conn net.Conn, host *app.Host, address string) {
	t.Helper()
	cookie := host.TestSessionAt(address)
	if _, err := io.WriteString(conn, "GET /api/events HTTP/1.1\r\nHost: "+address+"\r\nCookie: "+cookie.Name+"="+cookie.Value+"\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
}

// A client that opens the stream and stops reading is dropped, and its place is
// free again. One that reads is not.
func TestStuckStreamIsDropped(t *testing.T) {
	for name, reads := range map[string]bool{"one that stops": false, "one that reads": true} {
		t.Run(name, func(t *testing.T) {
			testutil.Bubble(t, func(t *testing.T) {
				defer app.SetEventTimes(time.Hour, time.Hour)()
				host := newHost(t, app.HostOptions{ConfigDir: t.TempDir()})
				conn := servePipes(t, host.Handler())()
				askForEvents(t, conn, host, "127.0.0.1:15580")
				answer := bufio.NewReader(conn)
				for line := ""; line != "retry: 3000\n"; {
					var err error
					if line, err = answer.ReadString('\n'); err != nil {
						t.Fatal(err)
					}
				}
				if reads {
					go func() { _, _ = io.Copy(io.Discard, answer) }()
				}
				// The server's limit for a whole answer is over by then.
				time.Sleep(time.Minute)
				host.PublishEvent(app.EventPreview, strings.Repeat("x", 64<<10))
				time.Sleep(time.Minute)
				synctest.Wait()
				if n := host.EventClients(); n != 0 && !reads || n != 1 && reads {
					t.Errorf("%d streams a minute later", n)
				}
				_ = conn.Close()
				synctest.Wait()
			})
		})
	}
}

// A client that goes away gives its place back.
func TestStreamOfAClientThatGoesIsEnded(t *testing.T) {
	defer app.SetEventTimes(time.Hour, time.Hour)()
	host := servedHost(t, false)
	conn, err := net.Dial("tcp", host.Addr())
	if err != nil {
		t.Fatal(err)
	}
	askForEvents(t, conn, host, host.Addr())
	waitFor(t, "the stream", func() bool { return host.EventClients() == 1 })
	_ = conn.Close()
	waitFor(t, "the place", func() bool { return host.EventClients() == 0 })
}

// The names the program answers to, as they come over a real connection: the
// other tests set the Host of a request by hand. What a proxy adds has no say.
func TestHostRuleOnAConnection(t *testing.T) {
	host := servedHost(t, false)
	for name, c := range map[string]struct{ head, want string }{
		"its own":                          {"GET /healthz HTTP/1.1\r\nHost: 127.0.0.1", "200"},
		"another":                          {"GET /healthz HTTP/1.1\r\nHost: evil.example", "421"},
		"another, with X-Forwarded-Host":   {"GET /healthz HTTP/1.1\r\nHost: evil.example\r\nX-Forwarded-Host: 127.0.0.1", "421"},
		"another, with Forwarded":          {"GET /healthz HTTP/1.1\r\nHost: evil.example\r\nForwarded: host=127.0.0.1", "421"},
		"another, with X-Original-Host":    {"GET /healthz HTTP/1.1\r\nHost: evil.example\r\nX-Original-Host: localhost\r\nX-Host: localhost", "421"},
		"its own, with X-Forwarded-Host":   {"GET /healthz HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Forwarded-Host: evil.example", "200"},
		"another in the request line":      {"GET http://evil.example/healthz HTTP/1.1\r\nHost: 127.0.0.1", "421"},
		"two of them":                      {"GET /healthz HTTP/1.1\r\nHost: 127.0.0.1\r\nHost: evil.example", "400"},
		"none, HTTP/1.0":                   {"GET /healthz HTTP/1.0", "421"},
		"an empty one":                     {"GET /healthz HTTP/1.1\r\nHost:", "421"},
		"a port that is not one":           {"GET /healthz HTTP/1.1\r\nHost: localhost:evil", "421"},
		"localhost as a label":             {"GET /healthz HTTP/1.1\r\nHost: localhost.evil.example", "421"},
		"an address as the start":          {"GET /healthz HTTP/1.1\r\nHost: [::1].evil.example", "421"},
		"IPv6 with a port":                 {"GET /healthz HTTP/1.1\r\nHost: [::1]:15580", "200"},
		"an IPv4 address written as IPv6":  {"GET /healthz HTTP/1.1\r\nHost: [::ffff:127.0.0.1]", "200"},
		"a dot at the end":                 {"GET /healthz HTTP/1.1\r\nHost: localhost.", "200"},
		"two dots at the end":              {"GET /healthz HTTP/1.1\r\nHost: localhost..", "421"},
		"127.1":                            {"GET /healthz HTTP/1.1\r\nHost: 127.1", "421"},
		"an address as one number":         {"GET /healthz HTTP/1.1\r\nHost: 2130706433", "421"},
		"an address in hexadecimal":        {"GET /healthz HTTP/1.1\r\nHost: 0x7f.0.0.1", "421"},
		"a user part":                      {"GET /healthz HTTP/1.1\r\nHost: evil.example@127.0.0.1", "400"},
		"a path":                           {"GET /healthz HTTP/1.1\r\nHost: 127.0.0.1/evil.example", "400"},
		"its own in letters of full width": {"GET /healthz HTTP/1.1\r\nHost: \uff4c\uff4f\uff43\uff41\uff4c\uff48\uff4f\uff53\uff54", "400"},
	} {
		conn, err := net.Dial("tcp", host.Addr())
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
		_, _ = io.WriteString(conn, c.head+"\r\nConnection: close\r\n\r\n")
		line, _ := bufio.NewReader(conn).ReadString('\n')
		if _, status, _ := strings.Cut(line, " "); !strings.HasPrefix(status, c.want+" ") {
			t.Errorf("%s: %q, want %s", name, line, c.want)
		}
		_ = conn.Close()
	}
}

// Every reading route, asked as the owner's page asks it, is answered while one run
// after another is started and stopped and messages come in. The race detector
// has the rest to say.
func TestEveryRouteAnswersThroughARestart(t *testing.T) {
	useProgramGlobals(t)
	f := testutil.NewFakeServer(t)
	host := servedHost(t, false)
	old := core.ConfigFilePath
	core.ConfigFilePath = t.TempDir() + "/config.yaml"
	t.Cleanup(func() { core.ConfigFilePath = old })
	cookie := host.TestSessionAt(host.Addr())
	routes := []string{
		"GET /api/status", "GET /api/messages", "GET /api/config", "GET /metrics", "GET /healthz", "GET /api/llm/signin", "GET /api/tracks",
		"GET /api/access", "GET /api/schema", "GET /api/replay", "GET /api/session", "POST /api/draft/check",
	}
	answered, good := make([]atomic.Int64, len(routes)), make([]atomic.Int64, len(routes))
	stop := make(chan struct{})
	var polled sync.WaitGroup
	for i, route := range routes {
		method, path, _ := strings.Cut(route, " ")
		polled.Go(func() {
			client := &http.Client{Transport: &http.Transport{}, Timeout: 30 * time.Second}
			defer client.CloseIdleConnections()
			for {
				select {
				case <-stop:
					return
				default:
				}
				var body io.Reader
				if method == http.MethodPost {
					body = strings.NewReader("{}")
				}
				req, _ := http.NewRequest(method, "http://"+host.Addr()+path, body)
				req.Header.Set("Content-Type", "application/json")
				req.AddCookie(cookie)
				resp, err := client.Do(req)
				if err != nil {
					t.Errorf("%s: %v", route, err)
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusInternalServerError {
					t.Errorf("%s: %d", route, resp.StatusCode)
				}
				if resp.StatusCode == http.StatusOK {
					good[i].Add(1)
				}
				answered[i].Add(1)
			}
		})
	}
	defer func() { close(stop); polled.Wait() }()
	events := openStream(t, host, cookie)
	go func() {
		for range events {
		}
	}()
	// everyRoute waits until each route has been asked and answered from now on.
	everyRoute := func(when string) {
		for i := range routes {
			from := answered[i].Load()
			waitFor(t, routes[i]+" "+when, func() bool { return t.Failed() || answered[i].Load() >= from+2 })
		}
	}
	for run := range 5 {
		text := bytes.Replace(webhookConfig(f.URL, 1+run%3), []byte("LogLevel: warn"), []byte("LogLevel: warn, HTTPServer: {Tracks: true}"), 1)
		if err := host.Start(context.Background(), text, t.TempDir(), "restart.yaml"); err != nil {
			t.Fatal(err)
		}
		q := host.Run().Queue
		for range 20 {
			app.Ingest("test", "", []byte(strings.TrimSpace(line(madeUpACARS, "MADE UP"))), q, q.Add)
		}
		everyRoute("while a run is up")
		host.Stop()
		everyRoute("while none is")
	}
	for i, route := range routes {
		if good[i].Load() == 0 && route != "POST /api/draft/check" {
			t.Errorf("%s never gave what it was asked for", route)
		}
	}
}
