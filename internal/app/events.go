package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// The server-sent events of GET /api/events, which the Host serves for as long
// as it runs: a restart of the Run does not end a stream.
const (
	// MaxEventClients is how many streams are served at once.
	MaxEventClients = 20
	// eventRetry is what a browser waits before it connects again, in milliseconds.
	eventRetry = 3000
	// eventBacklog is how many events a stream may fall behind before it is told
	// to fetch again.
	eventBacklog = 64
)

// Event names. resync is sent when a stream is opened and when it has missed
// events, and means the page is to fetch what it shows again.
const (
	EventStatus  = "status"
	EventMessage = "message"
	EventDraft   = "draft"
	EventApply   = "apply"
	EventReplay  = "replay"
	EventPreview = "preview"
	eventResync  = "resync"
)

// How often a stream is pinged, and how often it gets the status while a Run is
// up. Variables so that a test need not wait.
var (
	eventPingEvery   = 25 * time.Second
	eventStatusEvery = 5 * time.Second
)

// event is one message of a stream. data is one line of JSON.
type event struct {
	id   uint64
	name string
	data []byte
}

// eventClient is one open stream, as the hub sees it.
type eventClient struct {
	c chan event
	// Events the stream missed because it did not read them.
	lost atomic.Uint64
}

// eventHub hands the events of the Host to the open streams.
type eventHub struct {
	mu      sync.Mutex
	clients map[*eventClient]struct{}
	last    atomic.Uint64
}

func newEventHub() *eventHub { return &eventHub{clients: map[*eventClient]struct{}{}} }

// next is the id of the next event. Ids are unique and rise as events are
// published; those a stream makes for itself (sendNow) are not ordered against
// them, and nothing reads Last-Event-ID.
func (e *eventHub) next() uint64 { return e.last.Add(1) }

// add opens a stream, unless there are enough already.
func (e *eventHub) add() (*eventClient, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.clients) >= MaxEventClients {
		return nil, false
	}
	c := &eventClient{c: make(chan event, eventBacklog)}
	e.clients[c] = struct{}{}
	return c, true
}

func (e *eventHub) remove(c *eventClient) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.clients, c)
}

// listening is whether any stream is open.
func (e *eventHub) listening() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.clients) > 0
}

// publish sends an event to every stream, or to those named, and never waits: a
// stream that is behind misses it, and is told to fetch again.
func (e *eventHub) publish(name string, v any, to ...*eventClient) {
	if !e.listening() {
		return
	}
	data, err := json.Marshal(v)
	if err != nil {
		log.Debug(core.Aside("event %s left out: %v", name, err))
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ev := event{id: e.next(), name: name, data: data}
	for c := range e.clients {
		if len(to) > 0 && !slices.Contains(to, c) {
			continue
		}
		select {
		case c.c <- ev:
		default:
			c.lost.Add(1)
		}
	}
}

// PublishEvent sends an event to the open streams: the draft, apply, replay and
// preview events are the jobs' to send, as their state changes.
func (h *Host) PublishEvent(name string, v any) { h.hub.publish(name, v) }

// publishStatus sends the status to the open streams. Reading the status and
// sending it is one step under pubMu, for every caller (the Host's own changes
// and the news worker alike), so an older status is never sent after a newer
// one. A status that says what the one before said is not sent again. pubMu is
// taken with no other lock held, and the status and the hub take theirs inside it.
func (h *Host) publishStatus() {
	h.pubMu.Lock()
	defer h.pubMu.Unlock()
	if !h.hub.listening() {
		// A page that connects later is sent the status then, so nothing is owed it.
		h.lastPublished = nil
		return
	}
	status := h.Status()
	data, err := json.Marshal(status)
	if err == nil && bytes.Equal(data, h.lastPublished) {
		return
	}
	h.lastPublished = data
	h.hub.publish(EventStatus, status)
}

// queueStatus gives one stream the status of this moment. It goes through the
// stream's queue, behind the ones that were published before it.
func (h *Host) queueStatus(c *eventClient) {
	h.pubMu.Lock()
	defer h.pubMu.Unlock()
	h.hub.publish(EventStatus, h.Status(), c)
}

func (h *Host) registerEvents(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/events", h.serveEvents)
}

// serveEvents streams events until the client goes, its session ends or the
// server stops. It starts with a resync and the status, so a page that has just
// connected, or connected again, has the whole of it.
func (h *Host) serveEvents(w http.ResponseWriter, r *http.Request) {
	// The route for GET also gets HEAD, which must not hold a client's place.
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "text/event-stream")
		return
	}
	client, ok := h.hub.add()
	if !ok {
		authError(w, http.StatusServiceUnavailable, "too_many", map[string]any{"message": "too many pages are open on the event stream"})
		return
	}
	defer h.hub.remove(client)
	// A change that was not published (no stream was open) is not what the last
	// send said, so a status equal to the last one sent is owed to this stream.
	h.pubMu.Lock()
	h.lastPublished = nil
	h.pubMu.Unlock()
	records, unsubscribe := h.records.Subscribe()
	defer unsubscribe()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	control := http.NewResponseController(w)
	// A client that stops reading is dropped after httpWriteWait.
	write := func(text string) bool {
		_ = control.SetWriteDeadline(time.Now().Add(httpWriteWait))
		if _, err := fmt.Fprint(w, text); err != nil {
			return false
		}
		return control.Flush() == nil
	}
	send := func(ev event) bool {
		return write(fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", ev.id, ev.name, ev.data))
	}
	sendNow := func(name string, v any) bool {
		data, err := json.Marshal(v)
		if err != nil {
			return true
		}
		return send(event{id: h.hub.next(), name: name, data: data})
	}
	if !write(fmt.Sprintf("retry: %d\n\n", eventRetry)) || !sendNow(eventResync, struct{}{}) {
		return
	}
	h.queueStatus(client)

	ping := time.NewTicker(eventPingEvery)
	defer ping.Stop()
	status := time.NewTicker(eventStatusEvery)
	defer status.Stop()
	var lostRecords, lostEvents uint64
	for {
		// Missed events: the page fetches again. Said once for each miss.
		if n, m := records.Lost(), client.lost.Load(); n != lostRecords || m != lostEvents {
			lostRecords, lostEvents = n, m
			// What is queued is older than the fetch the resync asks for.
		drain:
			for {
				select {
				case <-records.C():
				case <-client.c:
				default:
					break drain
				}
			}
			if !sendNow(eventResync, struct{}{}) {
				return
			}
		}
		// What to send, decided after the session is checked: a message carries
		// private text, so nothing goes to a session that has ended.
		var out func() bool
		select {
		case <-r.Context().Done():
			return
		case rec := <-records.C():
			out = func() bool { return sendNow(EventMessage, rec) }
		case ev := <-client.c:
			out = func() bool { return send(ev) }
		case <-status.C:
			// While a Run is up; a change in between is published as it happens.
			out = func() bool {
				if h.run() != nil {
					h.queueStatus(client)
				}
				return true
			}
		case <-ping.C:
			out = func() bool { return write(": ping\n\n") }
		}
		// An open stream counts as use of the session, so only one that has
		// ended (a logout, a revoke, or the limit of its age) closes it. The
		// status tick checks too, so an idle stream ends within one status interval.
		// shortcut: a page that is left open keeps its session from idling out.
		ok := h.Auth().SessionValid(r) && out()
		if !ok {
			return
		}
	}
}
