package app_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// sseEvent is one event of a stream. A comment has the name ": ping", and the
// retry line the name "retry".
type sseEvent struct{ id, name, data string }

// openStream connects to the event stream as the owner of cookie, and returns
// what it sends. The channel is closed when the stream ends.
func openStream(t *testing.T, host *app.Host, cookie *http.Cookie) <-chan sseEvent {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://"+host.Addr()+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	client := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
	events := make(chan sseEvent, 512)
	go func() {
		defer close(events)
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 1<<20), 1<<20)
		var cur sseEvent
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case line == "":
				if cur.name != "" {
					events <- cur
				}
				cur = sseEvent{}
			case line == ": ping":
				events <- sseEvent{name: ": ping"}
			case strings.HasPrefix(line, "retry: "):
				events <- sseEvent{name: "retry", data: strings.TrimPrefix(line, "retry: ")}
			case strings.HasPrefix(line, "id: "):
				cur.id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				cur.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				cur.data = strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	return events
}

// next waits for an event named name, and returns it with the ones before it.
func next(t *testing.T, events <-chan sseEvent, name string) (sseEvent, []sseEvent) {
	t.Helper()
	var before []sseEvent
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatalf("the stream ended while waiting for %q after %v", name, before)
			}
			if ev.name == name {
				return ev, before
			}
			before = append(before, ev)
		case <-timeout:
			t.Fatalf("no %q event; got %v", name, before)
		}
	}
}

// The stream starts with retry, a resync and the status, and then carries the
// status, the messages and what the jobs publish, each with an id that goes up,
// with a ping between.
func TestEventsTypesAndIDs(t *testing.T) {
	defer app.SetEventTimes(30*time.Millisecond, time.Hour)()
	useProgramGlobals(t)
	host := servedHost(t, false)
	if err := host.Start(context.Background(), []byte("ACARSProcessorSettings: {LogLevel: warn}\nSteps: []\n"), t.TempDir(), "events.yaml"); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	events := openStream(t, host, host.TestSessionAt(host.Addr()))

	first := <-events
	if first.name != "retry" || first.data != "3000" {
		t.Fatalf("the first line is %+v", first)
	}
	if resync := <-events; resync.name != "resync" || resync.data != "{}" || resync.id == "" {
		t.Errorf("then %+v", resync)
	}
	status, _ := next(t, events, "status")
	var got app.Status
	if err := json.Unmarshal([]byte(status.data), &got); err != nil || got.Run.State != "running" || got.Run.ID != 1 {
		t.Errorf("status event %v: %s", err, status.data)
	}
	// A message is one record, upserted by its id.
	addRecord(host, "N00001", core.StateSent)
	message, _ := next(t, events, "message")
	var rec app.Record
	if err := json.Unmarshal([]byte(message.data), &rec); err != nil || rec.ID != "m1" || rec.Tail != "N00001" {
		t.Errorf("message event %v: %s", err, message.data)
	}
	// The jobs publish their own.
	for _, name := range []string{app.EventDraft, app.EventApply, app.EventReplay, app.EventPreview} {
		host.PublishEvent(name, map[string]string{"state": name})
		ev, _ := next(t, events, name)
		if !strings.Contains(ev.data, name) {
			t.Errorf("%s: %s", name, ev.data)
		}
	}
	// A ping comes by itself, and the ids only go up.
	next(t, events, ": ping")
	var ids []int
	deadline := time.After(5 * time.Second)
	for len(ids) < 4 {
		host.PublishEvent(app.EventPreview, struct{}{})
		select {
		case ev := <-events:
			if ev.name == ": ping" || ev.name == "retry" {
				if ev.id != "" {
					t.Errorf("%s has an id", ev.name)
				}
				continue
			}
			n, err := strconv.Atoi(ev.id)
			if err != nil {
				t.Fatalf("%s has the id %q", ev.name, ev.id)
			}
			ids = append(ids, n)
		case <-deadline:
			t.Fatal("no events")
		}
	}
	for i := 1; i < len(ids); i++ {
		if ids[i] <= ids[i-1] {
			t.Errorf("ids do not go up: %v", ids)
		}
	}
	// The names are fixed.
	wantNames(t, "events", []string{app.EventStatus, app.EventMessage, app.EventDraft, app.EventApply, app.EventReplay, app.EventPreview},
		[]string{"status", "message", "draft", "apply", "replay", "preview"})
}

// A Run restart does not end the stream: the status that follows is of the new
// run, with another id and start.
func TestEventsSurviveRunRestart(t *testing.T) {
	defer app.SetEventTimes(time.Hour, time.Hour)()
	useProgramGlobals(t)
	host := servedHost(t, false)
	cfg := []byte("ACARSProcessorSettings: {LogLevel: warn}\nSteps: []\n")
	if err := host.Start(context.Background(), cfg, t.TempDir(), "one.yaml"); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	var before app.Status
	getJSON(t, host, "/api/status", &before)
	events := openStream(t, host, host.TestSessionAt(host.Addr()))
	next(t, events, "status")

	host.Stop()
	stopping := map[string]bool{}
	for !stopping["stopped"] {
		ev, _ := next(t, events, "status")
		var s app.Status
		if err := json.Unmarshal([]byte(ev.data), &s); err != nil {
			t.Fatal(err)
		}
		stopping[s.Run.State] = true
	}
	if !stopping["stopping"] {
		t.Errorf("the stream did not show the run stopping: %v", stopping)
	}
	if err := host.Start(context.Background(), cfg, t.TempDir(), "two.yaml"); err != nil {
		t.Fatal(err)
	}
	var after app.Status
	for after.Run.State != "running" {
		ev, _ := next(t, events, "status")
		if err := json.Unmarshal([]byte(ev.data), &after); err != nil {
			t.Fatal(err)
		}
	}
	if after.Run.ID == before.Run.ID || after.Run.StartedAt == nil || before.Run.StartedAt == nil || after.Run.StartedAt.Before(*before.Run.StartedAt) {
		t.Errorf("run %d at %v became run %d at %v", before.Run.ID, before.Run.StartedAt, after.Run.ID, after.Run.StartedAt)
	}
	// And it goes on carrying messages.
	addRecord(host, "N00002", core.StateSent)
	if ev, _ := next(t, events, "message"); !strings.Contains(ev.data, "N00002") {
		t.Errorf("message after the restart: %s", ev.data)
	}
}

// At most 20 streams; a HEAD takes no place; a stream whose session has ended
// is closed; a stop of the server closes the rest.
func TestEventsLimitsAndEnds(t *testing.T) {
	defer app.SetEventTimes(20*time.Millisecond, time.Hour)()
	host := servedHost(t, false)
	cookie := host.TestSessionAt(host.Addr())
	var streams []<-chan sseEvent
	for range app.MaxEventClients {
		events := openStream(t, host, cookie)
		streams = append(streams, events)
	}
	waitFor(t, "20 clients", func() bool { return host.EventClients() == app.MaxEventClients })
	req, err := http.NewRequest(http.MethodGet, "http://"+host.Addr()+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	_ = resp.Body.Close()
	if resp.StatusCode != 503 || body["error"] != "too_many" {
		t.Errorf("the 21st stream: %d %v", resp.StatusCode, body)
	}
	head, _ := http.NewRequest(http.MethodHead, req.URL.String(), nil)
	head.AddCookie(cookie)
	if resp, err := http.DefaultClient.Do(head); err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Errorf("HEAD: %v %v", resp, err)
	} else {
		_ = resp.Body.Close()
	}

	// A logout ends the streams of that session, at the next ping (or status).
	logout(t, host, cookie)
	for i, events := range streams {
		timeout := time.After(10 * time.Second)
	drain:
		for {
			select {
			case _, ok := <-events:
				if !ok {
					break drain
				}
			case <-timeout:
				t.Fatalf("stream %d is still open after the logout", i)
			}
		}
	}
	waitFor(t, "no clients", func() bool { return host.EventClients() == 0 })

	// A server that stops closes every stream.
	var open []<-chan sseEvent
	for range 3 {
		events := openStream(t, host, host.TestSessionAt(host.Addr()))
		next(t, events, "status")
		open = append(open, events)
	}
	host.Close()
	for i, events := range open {
		timeout := time.After(10 * time.Second)
	closed:
		for {
			select {
			case _, ok := <-events:
				if !ok {
					break closed
				}
			case <-timeout:
				t.Fatalf("stream %d is still open after the server stopped", i)
			}
		}
	}
}

// logout posts a logout of cookie's session.
func logout(t *testing.T, host *app.Host, cookie *http.Cookie) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, "http://"+host.Addr()+"/api/logout", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatalf("logout: %d", resp.StatusCode)
	}
}

// A stream carries nothing once its session has ended: not a message, which has
// private text, and an idle one is closed within a status interval, not a ping.
func TestEventsEndWithTheirSession(t *testing.T) {
	defer app.SetEventTimes(time.Hour, 40*time.Millisecond)()
	useProgramGlobals(t)
	host := servedHost(t, false)
	if err := host.Start(context.Background(), []byte("ACARSProcessorSettings: {LogLevel: warn}\nSteps: []\n"), t.TempDir(), "end.yaml"); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()

	// A message sent after the logout does not reach the stream.
	cookie := host.TestSessionAt(host.Addr())
	events := openStream(t, host, cookie)
	next(t, events, "status")
	logout(t, host, cookie)
	addRecord(host, "N00077", core.StateSent)
	timeout := time.After(10 * time.Second)
	for open := true; open; {
		select {
		case ev, ok := <-events:
			if !ok {
				open = false
			} else if ev.name == "message" {
				t.Fatalf("a message reached a stream after its logout: %s", ev.data)
			}
		case <-timeout:
			t.Fatal("the stream is still open after the logout")
		}
	}

	// With nothing to send, the status tick ends it.
	cookie = host.TestSessionAt(host.Addr())
	events = openStream(t, host, cookie)
	next(t, events, "status")
	logout(t, host, cookie)
	timeout = time.After(10 * time.Second)
	for open := true; open; {
		select {
		case _, ok := <-events:
			open = ok
		case <-timeout:
			t.Fatal("an idle stream is still open after the logout")
		}
	}
}

// While a Run is up the status comes by itself, with no change to trigger it,
// and it stops coming once the run is stopped.
func TestEventsStatusTick(t *testing.T) {
	defer app.SetEventTimes(time.Hour, 30*time.Millisecond)()
	useProgramGlobals(t)
	host := servedHost(t, false)
	if err := host.Start(context.Background(), []byte("ACARSProcessorSettings: {LogLevel: warn}\nSteps: []\n"), t.TempDir(), "tick.yaml"); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	events := openStream(t, host, host.TestSessionAt(host.Addr()))
	first, _ := next(t, events, "status")
	var base app.Status
	if err := json.Unmarshal([]byte(first.data), &base); err != nil {
		t.Fatal(err)
	}
	if base.Run.State == "stopped" {
		t.Fatalf("the first status is of a stopped run: %+v", base.Run)
	}
	// Nothing changed the run and no other event came between: each status
	// after the first can only be the tick.
	for range 2 {
		ev, between := next(t, events, "status")
		if len(between) != 0 {
			t.Fatalf("events between the statuses: %+v", between)
		}
		var s app.Status
		if err := json.Unmarshal([]byte(ev.data), &s); err != nil {
			t.Fatal(err)
		}
		if s.Run.ID != base.Run.ID || s.Run.State != base.Run.State {
			t.Fatalf("the run changed between statuses, so it was not a tick: %+v then %+v", base.Run, s.Run)
		}
	}

	host.Stop()
	for {
		ev, _ := next(t, events, "status")
		var s app.Status
		if err := json.Unmarshal([]byte(ev.data), &s); err != nil {
			t.Fatal(err)
		}
		if s.Run.State == "stopped" {
			break
		}
	}
	// Anything already queued has been read by now; more would be a tick.
	time.Sleep(100 * time.Millisecond)
	for queued := true; queued; {
		select {
		case _, open := <-events:
			if !open {
				t.Fatal("the stream has ended")
			}
		default:
			queued = false
		}
	}
	select {
	case ev, open := <-events:
		t.Errorf("an event %+v arrived with the run stopped, or the stream ended (open: %v)", ev, open)
	case <-time.After(300 * time.Millisecond):
	}
}

// The status that comes by itself never goes before an older one that a slow
// stream has not read yet: the page would show what is over.
func TestEventsStatusesComeInOrder(t *testing.T) {
	defer app.SetEventTimes(time.Hour, time.Millisecond)()
	useProgramGlobals(t)
	host, w, stop := slowStream(t)
	defer stop()
	if err := host.Start(context.Background(), []byte("ACARSProcessorSettings: {LogLevel: warn}\nSteps: []\n"), t.TempDir(), "order.yaml"); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	host.PublishStatus()
	<-w.held
	for range 40 {
		host.PublishStatus()
	}
	host.PublishEvent(app.EventDraft, struct{}{})
	w.release()
	waitFor(t, "the last event", func() bool { return strings.Contains(w.text(), "event: draft") })
	var last time.Time
	for _, line := range strings.Split(w.text(), "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		var s app.Status
		if !ok || json.Unmarshal([]byte(data), &s) != nil || s.Now.IsZero() {
			continue
		}
		if s.Now.Before(last) {
			t.Fatalf("a status of %v follows one of %v", s.Now, last)
		}
		last = s.Now
	}
}

// slowWriter is a response that blocks its next write once hold is set.
type slowWriter struct {
	mu       sync.Mutex
	header   http.Header
	body     strings.Builder
	hold     bool
	held     chan struct{} // closed when the first write is held
	released chan struct{}
	once     sync.Once
}

// release lets the held write go, once however often it is called.
func (w *slowWriter) release() { w.once.Do(func() { close(w.released) }) }

func (w *slowWriter) Header() http.Header { return w.header }
func (w *slowWriter) WriteHeader(int)     {}
func (w *slowWriter) Flush()              {}
func (w *slowWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	hold := w.hold
	w.hold = false
	w.mu.Unlock()
	if hold {
		close(w.held)
		<-w.released
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.Write(p)
}

func (w *slowWriter) text() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.String()
}

// slowStream serves an event stream of a new Host into a slowWriter, and waits
// for the status that follows the first resync.
func slowStream(t *testing.T) (host *app.Host, w *slowWriter, stop func()) {
	t.Helper()
	host = newHost(t, app.HostOptions{ConfigDir: t.TempDir()})
	if err := host.Auth().SetAllowedHosts([]string{"x"}); err != nil {
		t.Fatal(err)
	}
	w = &slowWriter{header: http.Header{}, held: make(chan struct{}), released: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	r := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
	r.Host = "x"
	r.AddCookie(host.TestSessionAt(host.Addr()))
	done := make(chan struct{})
	go func() {
		defer close(done)
		host.Handler().ServeHTTP(w, r)
	}()
	waitFor(t, "the status", func() bool { return strings.Contains(w.text(), "event: status") })
	if n := strings.Count(w.text(), "event: resync"); n != 1 {
		t.Fatalf("%d resyncs at the start", n)
	}
	w.mu.Lock()
	w.hold = true
	w.mu.Unlock()
	return host, w, func() {
		// A test that failed while the write was held must not hang on it.
		w.release()
		cancel()
		<-done
	}
}

// A stream that cannot keep up misses records, and is told to fetch again.
func TestEventsResyncAfterMissedRecords(t *testing.T) {
	defer app.SetEventTimes(time.Hour, time.Hour)()
	host, w, stop := slowStream(t)
	// The first record is taken and blocks the stream in its write; the rest
	// fill what it may fall behind by, and overflow it.
	addRecord(host, "N00001", core.StateSent)
	<-w.held
	for i := range 200 {
		addRecord(host, "N0"+strconv.Itoa(i+2), core.StateSent)
	}
	w.release()
	waitFor(t, "a second resync", func() bool { return strings.Count(w.text(), "event: resync") >= 2 })
	stop()
	if !strings.HasPrefix(w.text(), "retry: 3000\n\n") {
		t.Errorf("the stream starts with %q", w.text()[:min(40, len(w.text()))])
	}
}

// The same for the events the jobs publish, with no record at all: more than
// the stream may fall behind by are dropped for it, and it is told to fetch again.
func TestEventsResyncAfterMissedEvents(t *testing.T) {
	defer app.SetEventTimes(time.Hour, time.Hour)()
	host, w, stop := slowStream(t)
	defer stop()
	host.PublishEvent(app.EventPreview, struct{}{})
	<-w.held
	for range 200 {
		host.PublishEvent(app.EventPreview, struct{}{})
	}
	w.release()
	waitFor(t, "a second resync", func() bool { return strings.Count(w.text(), "event: resync") >= 2 })
	// What was queued before the resync is dropped, not sent after it.
	// Exactly the one preview whose write was held: the 200 queued behind it
	// are dropped, and one more is not queued after the resync.
	if n := strings.Count(w.text(), "event: preview"); n != 1 {
		t.Errorf("%d preview events were sent, want only the one that was being written", n)
	}
}
