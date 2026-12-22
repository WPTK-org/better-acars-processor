package main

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

	log "github.com/sirupsen/logrus"
)

// HTTPServerConfig is the server for health, metrics and recent messages.
type HTTPServerConfig struct {
	// Address to serve /healthz, /metrics, /api/messages (the last 200 messages) and /events (the same as they happen) on. Empty is off. There is no login: anyone who can reach an address that is not loopback can read message text and positions. Such an address also has no Host check, so a web page can reach it through DNS rebinding even if it is published only to localhost, as with a container port.
	Address string `json:",omitempty" jsonschema:"example=127.0.0.1:8080" default:"127.0.0.1:8080"`
	// Keep every position a message or an ADS-B annotator gives, in the database, and serve them: /api/tracks lists the aircraft, and /api/tracks/{tail or ICAO} gives one as GeoJSON. Positions are deleted with messages (Database.RetentionDays; without a database, after a day and at a stop). Needs Address.
	Tracks bool `json:",omitempty" default:"false"`
}

const (
	recentMessages = 200
	// Most /events clients at once, and the events one may fall behind.
	maxEventClients = 10
	eventBacklog    = 16
	httpWriteWait   = 10 * time.Second
	// How long a source may be disconnected before /healthz fails.
	maxDisconnected = 2 * time.Minute
)

// messageEvent is a processed message and what became of it.
type messageEvent struct {
	Time    time.Time `json:"time"`
	Outcome string    `json:"outcome"`
	// The step and filter that stopped it.
	Step    int       `json:"step,omitempty"`
	Filter  string    `json:"filter,omitempty"`
	Message APMessage `json:"message"`
}

// messageFeed keeps the newest events and hands new ones to /events clients.
type messageFeed struct {
	mu      sync.Mutex
	recent  []json.RawMessage
	clients map[chan []byte]struct{}
}

// publish never waits: a client that is behind misses the event. A nil feed
// does nothing.
func (f *messageFeed) publish(m APMessage, step int, filter string) {
	if f == nil {
		return
	}
	// The server has no login: no looked-up route or CPDLC instruction goes there.
	event := messageEvent{Time: time.Now(), Outcome: "finished", Message: withoutRoute(m)}
	if filter != "" {
		event.Outcome, event.Step, event.Filter = "filtered", step, filter
	}
	data, err := json.Marshal(event)
	if err != nil {
		log.Debug(Aside("message left out of the feed: %v", err))
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.recent) == recentMessages {
		f.recent = slices.Delete(f.recent, 0, 1)
	}
	f.recent = append(f.recent, data)
	for client := range f.clients {
		select {
		case client <- data:
		default:
		}
	}
}

// subscribe returns a channel of new events, unless there are enough clients.
func (f *messageFeed) subscribe() (chan []byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.clients) >= maxEventClients {
		return nil, false
	}
	if f.clients == nil {
		f.clients = map[chan []byte]struct{}{}
	}
	client := make(chan []byte, eventBacklog)
	f.clients[client] = struct{}{}
	return client, true
}

func (f *messageFeed) unsubscribe(client chan []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.clients, client)
}

// startHTTP listens on the configured address and serves until ctx is
// cancelled. It returns the feed for the pipeline, nil when the server is off.
func startHTTP(ctx context.Context, q *messageQueue) (*messageFeed, error) {
	address := config.ACARSProcessorSettings.HTTPServer.Address
	if address == "" {
		return nil, nil
	}
	listener, err := net.Listen("tcp", address)
	if err != nil && dryRun {
		// Most likely the running program has the address.
		log.Warn(Attention("dry run without the HTTP server: %v", err))
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("unable to start the HTTP server: %w", err)
	}
	at, ok := listener.Addr().(*net.TCPAddr)
	loopback := ok && at.IP.IsLoopback()
	if !loopback {
		log.Warn(Attention("the HTTP server on %s is not limited to this machine: message text and positions are readable without a login", listener.Addr()))
	}
	log.Info(Content("serving health, metrics and recent messages on http://%s", listener.Addr()))
	feed := &messageFeed{}
	q.running.Go(func() { serveHTTP(ctx, listener, httpHandler(feed, q.depth, loopback)) })
	return feed, nil
}

// serveHTTP serves until ctx is cancelled and the requests have ended.
func serveHTTP(ctx context.Context, listener net.Listener, handler http.Handler) {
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
		log.Error(Attention("HTTP server stopped: %v", err))
	}
	<-stopped
}

// httpHandler sends no CORS headers, so other web pages cannot read the
// replies. With loopbackOnly it also refuses a Host that is not this machine,
// which is what a page using DNS rebinding sends.
func httpHandler(feed *messageFeed, depth func() int, loopbackOnly bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", serveHealth)
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		writeMetrics(w, depth())
	})
	mux.HandleFunc("GET /api/messages", func(w http.ResponseWriter, _ *http.Request) {
		feed.mu.Lock()
		recent := slices.Clone(feed.recent)
		feed.mu.Unlock()
		if recent == nil {
			recent = []json.RawMessage{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(recent) // the client went away
	})
	if config.ACARSProcessorSettings.HTTPServer.Tracks {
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
func serveEvents(w http.ResponseWriter, r *http.Request, feed *messageFeed) {
	// The route for GET also gets HEAD, which must not hold a client's place.
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "text/event-stream")
		return
	}
	events, ok := feed.subscribe()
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
		if !state.up() && time.Since(state.since) > maxDisconnected {
			down = append(down, fmt.Sprintf("%s has been disconnected for %s", name, time.Since(state.since).Round(time.Second)))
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
		if !state.connectedAt.IsZero() {
			connected[label("source", name)] = 1
		}
	}
	filtered := map[string]uint64{}
	for key, n := range filteredBy.snapshot() {
		filtered[label("step", strconv.Itoa(key.step))+","+label("module", key.module)] = n
	}
	metric("source_connected", "gauge", connected)
	metric("received_total", "counter", labelled("source", received.snapshot()))
	metric("skipped_lines_total", "counter", single(badLines.Load()))
	metric("dropped_total", "counter", labelled("reason", droppedMessages.snapshot()))
	metric("queue_dropped_total", "counter", single(queueDrops.Load()))
	metric("queue_depth", "gauge", single(uint64(max(queued, 0))))
	metric("filtered_total", "counter", filtered)
	metric("finished_total", "counter", single(finished.Load()))
	metric("sent_total", "counter", labelled("module", sentTo.snapshot()))
	metric("send_failures_total", "counter", labelled("module", sendFailures.snapshot()))
	metric("panics_total", "counter", single(panics.Load()))
}
