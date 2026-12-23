package app_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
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
	events := openStream(t, host, host.TestSession())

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
	events := openStream(t, host, host.TestSession())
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
	time.Sleep(10 * time.Millisecond)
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
	if after.Run.ID == before.Run.ID || after.Run.StartedAt == nil || before.Run.StartedAt == nil || !after.Run.StartedAt.After(*before.Run.StartedAt) {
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
	cookie := host.TestSession()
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

	// A logout ends the streams of that session, at the next ping.
	logout, _ := http.NewRequest(http.MethodPost, "http://"+host.Addr()+"/api/logout", strings.NewReader("{}"))
	logout.Header.Set("Content-Type", "application/json")
	logout.AddCookie(cookie)
	out, err := http.DefaultClient.Do(logout)
	if err != nil {
		t.Fatal(err)
	}
	_ = out.Body.Close()
	if out.StatusCode != 204 {
		t.Fatalf("logout: %d", out.StatusCode)
	}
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

	// A server that stops closes the streams.
	events := openStream(t, host, host.TestSession())
	next(t, events, "status")
	host.Close()
	for range events {
	}
}

// slowWriter is a response that blocks a write while held.
type slowWriter struct {
	mu       sync.Mutex
	header   http.Header
	body     strings.Builder
	hold     bool
	released chan struct{}
}

func (w *slowWriter) Header() http.Header { return w.header }
func (w *slowWriter) WriteHeader(int)     {}
func (w *slowWriter) Flush()              {}
func (w *slowWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	hold, released := w.hold, w.released
	w.mu.Unlock()
	if hold {
		<-released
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

// A stream that cannot keep up misses records, and is told to fetch again.
func TestEventsResyncAfterMissedRecords(t *testing.T) {
	defer app.SetEventTimes(time.Hour, time.Hour)()
	host := app.NewHost(app.HostOptions{ConfigDir: t.TempDir()})
	if err := host.Auth().SetAllowedHosts([]string{"x"}); err != nil {
		t.Fatal(err)
	}
	w := &slowWriter{header: http.Header{}, released: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	r := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
	r.Host = "x"
	r.AddCookie(host.TestSession())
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
	// The first record is taken and blocks the stream in its write; the rest
	// fill what it may fall behind by, and overflow it.
	addRecord(host, "N00001", core.StateSent)
	time.Sleep(50 * time.Millisecond)
	for i := range 200 {
		addRecord(host, "N0"+strconv.Itoa(i+2), core.StateSent)
	}
	close(w.released)
	waitFor(t, "a second resync", func() bool { return strings.Count(w.text(), "event: resync") >= 2 })
	cancel()
	<-done
	if !strings.HasPrefix(w.text(), "retry: 3000\n\n") {
		t.Errorf("the stream starts with %q", w.text()[:min(40, len(w.text()))])
	}
	_ = io.Discard
}
