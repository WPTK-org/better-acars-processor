package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// tcpFeed is a source that connects to address.
func tcpFeed(name, address string) core.Feed {
	host, port, _ := net.SplitHostPort(address)
	n := 0
	for _, c := range port {
		n = n*10 + int(c-'0')
	}
	return core.Feed{Name: name, Setting: "ACARS", ACARSJSONConnection: core.ACARSJSONConnection{Host: host}, Port: n}
}

func stateOf(host *app.Host, name string) string {
	for _, s := range host.Status().Sources {
		if s.Name == name {
			return s.State
		}
	}
	return ""
}

// heldDials makes every dial to address wait for a verdict from the test: nil
// lets it through, an error fails it. It returns the way to give one and the way to free
// those that wait, and puts the dialer back when the test ends.
func heldDials(t *testing.T, address string) (verdict func(error), free func()) {
	t.Helper()
	old := core.Dialer.Control
	gate := make(chan error)
	done := make(chan struct{})
	core.Dialer.Control = func(_, addr string, _ syscall.RawConn) error {
		if addr != address {
			return nil
		}
		select {
		case err := <-gate:
			return err
		case <-done:
			return errors.New("test over")
		}
	}
	t.Cleanup(func() { core.Dialer.Control = old })
	var once sync.Once
	free = func() { once.Do(func() { close(done) }) }
	verdict = func(err error) {
		t.Helper()
		select {
		case gate <- err:
		case <-time.After(10 * time.Second):
			t.Fatal("no dial is waiting")
		}
	}
	return verdict, free
}

// A source whose first attempt is under way is connecting, not disconnected;
// it is disconnected only once an attempt has ended.
func TestSourceConnectingUntilFirstAttemptEnds(t *testing.T) {
	useProgramGlobals(t)
	host := servedHost(t, false)
	listener := listen(t, "127.0.0.1:0")
	address := listener.Addr().String()
	host.SetFeeds([]core.Feed{tcpFeed("acars", address)})
	host.Attach(&app.Runner{})
	verdict, free := heldDials(t, address)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	// After heldDials, so that it runs first: it stops the reader and waits for
	// it before the dialer is put back, and it frees a held dial first.
	t.Cleanup(func() { stop(); free(); <-done })
	app.SourceDisconnected("acars") // what the start of a run does
	go func() {
		defer close(done)
		app.ReadTCP(ctx, "acars", address, func([]byte) {})
	}()

	if s := stateOf(host, "acars"); s != "connecting" {
		t.Fatalf("first dial under way: %q, want connecting", s)
	}
	verdict(errors.New("refused"))
	waitFor(t, "disconnected after a failed dial", func() bool { return stateOf(host, "acars") == "disconnected" })
	// The wait before the retry, and the second dial, are disconnected too.
	verdict(nil)
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connected", func() bool { return stateOf(host, "acars") == "connected" })
	_ = conn.Close()
	waitFor(t, "disconnected after the connection ended", func() bool { return stateOf(host, "acars") == "disconnected" })
}

// A connection that is made and ends before anything else is an attempt that
// has ended: the source is never reported connecting after it.
func TestSourceConnectedThenEndedIsNotConnecting(t *testing.T) {
	useProgramGlobals(t)
	app.SourceDisconnected("acars")
	app.SourceConnected("acars")
	app.SourceDisconnected("acars")
	host := servedHost(t, false)
	host.SetFeeds([]core.Feed{{Name: "acars", Setting: "ACARS", ACARSJSONConnection: core.ACARSJSONConnection{Host: "h"}, Port: 1}})
	host.Attach(&app.Runner{})
	if s := stateOf(host, "acars"); s != "disconnected" {
		t.Errorf("%q, want disconnected", s)
	}
}

// statusWith waits up to limit for a status event that says source is in state.
func statusWith(t *testing.T, events <-chan sseEvent, source, state string, limit time.Duration) {
	t.Helper()
	timeout := time.After(limit)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatalf("the stream ended while waiting for %s %s", source, state)
			}
			if ev.name != "status" {
				continue
			}
			var s app.Status
			if err := json.Unmarshal([]byte(ev.data), &s); err != nil {
				t.Fatal(err)
			}
			for _, src := range s.Sources {
				if src.Name == source && src.State == state {
					return
				}
			}
		case <-timeout:
			t.Fatalf("no status with %s %s within %s", source, state, limit)
		}
	}
}

// A change of a source's state is published at once, not at the next tick.
func TestSourceChangeIsPublished(t *testing.T) {
	defer app.SetEventTimes(time.Hour, time.Hour)()
	useProgramGlobals(t)
	host := servedHost(t, false)
	listener := listen(t, "127.0.0.1:0")
	host.SetFeeds([]core.Feed{tcpFeed("acars", listener.Addr().String())})
	host.Attach(&app.Runner{})
	events := openStream(t, host, host.TestSessionAt(host.Addr()))
	next(t, events, "status")

	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { stop(); <-done })
	go func() {
		defer close(done)
		app.ReadTCP(ctx, "acars", listener.Addr().String(), func([]byte) {})
	}()
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	statusWith(t, events, "acars", "connected", 2*time.Second)
	_ = conn.Close()
	statusWith(t, events, "acars", "disconnected", 2*time.Second)
}

// Senders that connect to a listener do not change its state, so they publish
// nothing: a decoder that makes a connection for each message must not cause a
// status for each.
func TestListenerConnectionsPublishNothing(t *testing.T) {
	defer app.SetEventTimes(time.Hour, time.Hour)()
	useProgramGlobals(t)
	host := servedHost(t, false)
	host.SetFeeds([]core.Feed{{Name: "acars", Setting: "ACARS", ACARSJSONConnection: core.ACARSJSONConnection{Host: "127.0.0.1", Transport: core.TransportTCPListen}, Port: 1}})
	host.Attach(&app.Runner{})
	events := openStream(t, host, host.TestSessionAt(host.Addr()))
	next(t, events, "status")

	listener := listen(t, "127.0.0.1:0")
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { stop(); <-done })
	got := make(chan struct{}, 100)
	go func() {
		defer close(done)
		_, _ = app.ServeSenders(ctx, "acars", listener, func([]byte) { got <- struct{}{} })
	}()
	statusWith(t, events, "acars", "listening", 2*time.Second)

	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn, err := net.Dial("tcp", listener.Addr().String())
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte(`{"tail":"N00001"}` + "\n"))
			_ = conn.Close()
		}()
	}
	wg.Wait()
	for range 20 {
		select {
		case <-got:
		case <-time.After(5 * time.Second):
			t.Fatal("a sender's line did not arrive")
		}
	}
	select {
	case ev := <-events:
		t.Errorf("an event %s arrived while senders connected: %.200s", ev.name, ev.data)
	case <-time.After(300 * time.Millisecond):
	}
}

// Connecting counts for health and for the connected gauge as disconnected did.
func TestConnectingCountsAsDisconnected(t *testing.T) {
	long := time.Now().Add(-3 * time.Minute)
	for _, c := range []struct {
		name  string
		make  func()
		since time.Time
		want  int
	}{
		{"connecting, new", func() {}, time.Now(), 200},
		{"connecting, long", func() {}, long, 503},
		{"disconnected, new", func() { app.SourceAttemptEnded("acars") }, time.Now(), 200},
		{"disconnected, long", func() { app.SourceAttemptEnded("acars") }, long, 503},
		{"connected, not yet counting", func() { app.SourceConnected("acars") }, long, 503},
		{"connected, delivering", func() { app.SourceConnected("acars"); app.SourceDelivered("acars") }, long, 200},
	} {
		t.Run(c.name, func(t *testing.T) {
			useProgramGlobals(t)
			app.Sources.Store("acars", app.SourceState{Since: c.since})
			c.make()
			if code, body := get(t, handlerFor(t, 0), "x", "/healthz"); code != c.want {
				t.Errorf("health %d %s, want %d", code, body, c.want)
			}
			gauge := "0"
			if strings.HasPrefix(c.name, "connected") {
				gauge = "1"
			}
			_, metrics := get(t, handlerFor(t, 0), "x", "/metrics")
			if want := `acars_processor_source_connected{source="acars"} ` + gauge + "\n"; !strings.Contains(metrics, want) {
				t.Errorf("metrics lack %q:\n%s", want, metrics)
			}
		})
	}
}

// The status that was published last is the newest: a source's news and the
// Host's own changes, made at the same time, never leave an older status as
// the last word, and one change is one status.
func TestStatusEventsNeverGoBack(t *testing.T) {
	defer app.SetEventTimes(time.Hour, time.Hour)()
	useProgramGlobals(t)
	host := servedHost(t, false)
	host.SetFeeds([]core.Feed{{Name: "acars", Setting: "ACARS", ACARSJSONConnection: core.ACARSJSONConnection{Host: "h"}, Port: 1}})
	host.Attach(&app.Runner{})
	events := openStream(t, host, host.TestSessionAt(host.Addr()))
	next(t, events, "status")

	const rounds = 300
	stop := make(chan struct{})
	var noise sync.WaitGroup
	for range 3 {
		noise.Add(1)
		go func() {
			defer noise.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				app.SourceConnected("acars")
				app.SourceDisconnected("acars")
			}
		}()
	}
	// The run state changes one step at a time; the number in the path is the step.
	go func() {
		for i := 1; i <= rounds; i++ {
			host.Fail("f"+strconv.Itoa(i), nil, errors.New("x"))
		}
		close(stop)
	}()
	// The stream has a backlog of 64 events: a reader that falls behind loses
	// some and is told to fetch again (a resync). So the test does not need every
	// status: it needs the ones that arrive never to go back, and the host's own
	// final status to be seen, by an event or by the fetch after a resync.
	step := func(s app.Status) int {
		if len(s.Run.Lines) == 0 {
			return 0
		}
		n, _ := strconv.Atoi(strings.TrimPrefix(strings.Fields(s.Run.Lines[0])[1], "f"))
		return n
	}
	last, seen := 0, 0 // the newest event since the last resync; the newest seen at all
	timeout := time.After(30 * time.Second)
	for seen < rounds {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("the stream ended")
			}
			switch ev.name {
			case "resync":
				// Events after this one may be older than the fetch made here, so
				// the order is checked from the next event on.
				last = 0
				seen = max(seen, step(host.Status()))
			case "status":
				var s app.Status
				if err := json.Unmarshal([]byte(ev.data), &s); err != nil {
					t.Fatal(err)
				}
				n := step(s)
				if n == 0 {
					continue
				}
				if n < last {
					t.Fatalf("status %d was published after status %d", n, last)
				}
				last, seen = n, max(seen, n)
			}
		case <-timeout:
			t.Fatalf("the last status never came: at %d of %d", seen, rounds)
		}
	}
	noise.Wait()
}
