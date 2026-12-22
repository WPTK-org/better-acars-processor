package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

const (
	RecentMessages = 200
	// Most /events clients at once, and the events one may fall behind.
	MaxEventClients = 10
	EventBacklog    = 16
	httpWriteWait   = 10 * time.Second
	// How long a source may be disconnected before /healthz fails.
	maxDisconnected = 2 * time.Minute
)

// MessageEvent is a processed message and what became of it.
type MessageEvent struct {
	Time    time.Time `json:"time"`
	Outcome string    `json:"outcome"`
	// The step and filter that stopped it.
	Step    int            `json:"step,omitempty"`
	Filter  string         `json:"filter,omitempty"`
	Message core.APMessage `json:"message"`
}

// MessageFeed keeps the newest events and hands new ones to /events clients.
type MessageFeed struct {
	mu      sync.Mutex
	Recent  []json.RawMessage
	clients map[chan []byte]struct{}
}

// Publish never waits: a client that is behind misses the event. A nil feed
// does nothing.
func (f *MessageFeed) Publish(m core.APMessage, step int, filter string) {
	if f == nil {
		return
	}
	// The server has no login: no looked-up route or CPDLC instruction goes there.
	event := MessageEvent{Time: time.Now(), Outcome: "finished", Message: annotators.WithoutRoute(m)}
	if filter != "" {
		event.Outcome, event.Step, event.Filter = "filtered", step, filter
	}
	data, err := json.Marshal(event)
	if err != nil {
		log.Debug(core.Aside("message left out of the feed: %v", err))
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.Recent) == RecentMessages {
		f.Recent = slices.Delete(f.Recent, 0, 1)
	}
	f.Recent = append(f.Recent, data)
	for client := range f.clients {
		select {
		case client <- data:
		default:
		}
	}
}

// Subscribe returns a channel of new events, unless there are enough clients.
func (f *MessageFeed) Subscribe() (chan []byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.clients) >= MaxEventClients {
		return nil, false
	}
	if f.clients == nil {
		f.clients = map[chan []byte]struct{}{}
	}
	client := make(chan []byte, EventBacklog)
	f.clients[client] = struct{}{}
	return client, true
}

func (f *MessageFeed) unsubscribe(client chan []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.clients, client)
}

// StartHTTP listens on the configured address and serves until ctx is
// cancelled. It returns the feed for the pipeline, nil when the server is off.
func StartHTTP(ctx context.Context, q *MessageQueue) (*MessageFeed, error) {
	address := core.Settings.HTTPServer.Address
	if address == "" {
		return nil, nil
	}
	listener, err := net.Listen("tcp", address)
	if err != nil && core.DryRun {
		// Most likely the running program has the address.
		log.Warn(core.Attention("dry run without the HTTP server: %v", err))
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("unable to start the HTTP server: %w", err)
	}
	at, ok := listener.Addr().(*net.TCPAddr)
	loopback := ok && at.IP.IsLoopback()
	if !loopback {
		log.Warn(core.Attention("the HTTP server on %s is not limited to this machine: message text and positions are readable without a login", listener.Addr()))
	}
	log.Info(core.Content("serving health, metrics and recent messages on http://%s", listener.Addr()))
	feed := &MessageFeed{}
	q.Running.Go(func() { ServeHTTP(ctx, listener, HTTPHandler(feed, q.depth, loopback)) })
	return feed, nil
}

// ServeHTTP serves until ctx is cancelled and the requests have ended.
func ServeHTTP(ctx context.Context, listener net.Listener, handler http.Handler) {
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: httpWriteWait,
		WriteTimeout:      httpWriteWait,
		IdleTimeout:       time.Minute,
		// A stop ends the /events requests.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	stopped := make(chan struct{})
	go func() { //nolint:gosec // ctx is done by then, and the grace must outlive it
		defer close(stopped)
		<-ctx.Done()
		grace, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if server.Shutdown(grace) != nil {
			_ = server.Close()
		}
	}()
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		log.Error(core.Attention("HTTP server stopped: %v", err))
	}
	<-stopped
}

// HTTPHandler sends no CORS headers, so other web pages cannot read the
// replies. With loopbackOnly it also refuses a Host that is not this machine,
// which is what a page using DNS rebinding sends.
func HTTPHandler(feed *MessageFeed, depth func() int, loopbackOnly bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", serveHealth)
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		writeMetrics(w, depth())
	})
	mux.HandleFunc("GET /api/messages", func(w http.ResponseWriter, _ *http.Request) {
		feed.mu.Lock()
		recent := slices.Clone(feed.Recent)
		feed.mu.Unlock()
		if recent == nil {
			recent = []json.RawMessage{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(recent) // the client went away
	})
	if core.Settings.HTTPServer.Tracks {
		mux.HandleFunc("GET /api/tracks", serveTracks)
		mux.HandleFunc("GET /api/tracks/{aircraft}", serveTrack)
	}
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) { serveEvents(w, r, feed) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if loopbackOnly && !loopbackHost(r.Host) {
			http.Error(w, "this server only answers to a loopback name", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func loopbackHost(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}

// serveEvents streams the feed as server-sent events.
func serveEvents(w http.ResponseWriter, r *http.Request, feed *MessageFeed) {
	// The route for GET also gets HEAD, which must not hold a client's place.
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "text/event-stream")
		return
	}
	events, ok := feed.Subscribe()
	if !ok {
		http.Error(w, "too many clients", http.StatusServiceUnavailable)
		return
	}
	defer feed.unsubscribe(events)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	control := http.NewResponseController(w)
	// A client that stops reading is dropped after httpWriteWait.
	send := func(text ...[]byte) bool {
		_ = control.SetWriteDeadline(time.Now().Add(httpWriteWait))
		for _, part := range text {
			if _, err := w.Write(part); err != nil {
				return false
			}
		}
		return control.Flush() == nil
	}
	ok = send([]byte(": connected\n\n"))
	for ok {
		select {
		case <-r.Context().Done():
			return
		case event := <-events:
			ok = send([]byte("data: "), event, []byte("\n\n"))
		}
	}
}

// serveHealth fails while a source has been disconnected too long. No messages
// is not a failure: nights are quiet.
func serveHealth(w http.ResponseWriter, _ *http.Request) {
	var down []string
	for name, state := range sourceStates() {
		if !state.up() && time.Since(state.Since) > maxDisconnected {
			down = append(down, fmt.Sprintf("%s has been disconnected for %s", name, time.Since(state.Since).Round(time.Second)))
		}
	}
	if len(down) > 0 {
		slices.Sort(down)
		http.Error(w, strings.Join(down, "\n"), http.StatusServiceUnavailable)
		return
	}
	_, _ = io.WriteString(w, "ok\n")
}

var escapeLabel = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func label(name, value string) string {
	return name + `="` + escapeLabel.Replace(value) + `"`
}

// writeMetrics writes the counters in the Prometheus text format. Labels only
// ever hold a source, step number, module name or drop reason: nothing from a
// message.
func writeMetrics(w io.Writer, queued int) {
	metric := func(name, kind string, values map[string]uint64) {
		_, _ = fmt.Fprintf(w, "# TYPE acars_processor_%s %s\n", name, kind)
		for _, labels := range slices.Sorted(maps.Keys(values)) {
			braced := labels
			if braced != "" {
				braced = "{" + labels + "}"
			}
			_, _ = fmt.Fprintf(w, "acars_processor_%s%s %d\n", name, braced, values[labels])
		}
	}
	labelled := func(name string, counts map[string]uint64) map[string]uint64 {
		values := map[string]uint64{}
		for key, n := range counts {
			values[label(name, key)] = n
		}
		return values
	}
	single := func(n uint64) map[string]uint64 { return map[string]uint64{"": n} }

	connected := map[string]uint64{}
	for name, state := range sourceStates() {
		connected[label("source", name)] = 0
		if !state.ConnectedAt.IsZero() {
			connected[label("source", name)] = 1
		}
	}
	filtered := map[string]uint64{}
	for key, n := range FilteredBy.Snapshot() {
		filtered[label("step", strconv.Itoa(key.Step))+","+label("module", key.Module)] = n
	}
	metric("source_connected", "gauge", connected)
	metric("received_total", "counter", labelled("source", Received.Snapshot()))
	metric("skipped_lines_total", "counter", single(BadLines.Load()))
	metric("dropped_total", "counter", labelled("reason", DroppedMessages.Snapshot()))
	metric("queue_dropped_total", "counter", single(QueueDrops.Load()))
	metric("queue_depth", "gauge", single(uint64(max(queued, 0))))
	metric("filtered_total", "counter", filtered)
	metric("finished_total", "counter", single(Finished.Load()))
	metric("sent_total", "counter", labelled("module", core.SentTo.Snapshot()))
	metric("send_failures_total", "counter", labelled("module", core.SendFailures.Snapshot()))
	metric("panics_total", "counter", single(Panics.Load()))
	// Counted from the traces, by step id.
	steps := StepCounts.Snapshot()
	byStep := func(count func(StepCount) uint64) map[string]uint64 {
		values := make(map[string]uint64, len(steps))
		for id, n := range steps {
			values[label("step", id)] = count(n)
		}
		return values
	}
	metric("step_reached_total", "counter", byStep(func(n StepCount) uint64 { return n.Reached }))
	metric("step_filtered_total", "counter", byStep(func(n StepCount) uint64 { return n.Filtered }))
	metric("step_added_total", "counter", byStep(func(n StepCount) uint64 { return n.Added }))
	metric("step_sent_total", "counter", byStep(func(n StepCount) uint64 { return n.Sent }))
	metric("step_failed_total", "counter", byStep(func(n StepCount) uint64 { return n.Failed }))
	metric("step_held_total", "counter", byStep(func(n StepCount) uint64 { return n.Held }))
	metric("send_tries_total", "counter", byStep(func(n StepCount) uint64 { return n.Tries }))
}
