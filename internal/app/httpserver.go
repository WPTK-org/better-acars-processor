package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	stdlog "log"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	log "github.com/sirupsen/logrus"
)

const (
	httpWriteWait = 10 * time.Second
	// How long a source may be disconnected or not listening, or the database fail
	// to take a message, before /healthz fails.
	maxDisconnected = 2 * time.Minute
)

// serverErrors takes what a web server says of itself, such as a panic in a
// route, to the program's log. Without it that goes to standard error, which a
// Windows service and -log do not keep.
var serverErrors = stdlog.New(serverErrorLog{}, "", 0)

type serverErrorLog struct{}

func (serverErrorLog) Write(line []byte) (int, error) {
	log.Error(core.Attention("web server: %s", strings.TrimSpace(string(line))))
	return len(line), nil
}

// ServeHTTP serves until ctx is cancelled and the requests have ended.
func ServeHTTP(ctx context.Context, listener net.Listener, handler http.Handler) {
	server := &http.Server{
		Handler: handler,
		// For the headers and the body together. It is the limit of WriteTimeout,
		// which counts from the end of the headers: a body that takes longer
		// would have its answer lost.
		ReadTimeout:  httpWriteWait,
		WriteTimeout: httpWriteWait,
		IdleTimeout:  time.Minute,
		ErrorLog:     serverErrors,
		// A stop ends the requests that stream, such as /api/events.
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

func loopbackHost(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}

// serveHealth fails while a source has been disconnected or unable to listen too
// long, or the database has taken no message for as long. No messages
// is not a failure: nights are quiet. A request without a session is not told
// which source.
func serveHealth(w http.ResponseWriter, r *http.Request) {
	var down []string
	for name, state := range sourceStates() {
		away := time.Since(state.Since)
		switch {
		case away <= maxDisconnected || state.Listening:
		case state.Listener:
			down = append(down, fmt.Sprintf("%s has not been able to listen for %s", name, away.Round(time.Second)))
		case !state.up():
			down = append(down, fmt.Sprintf("%s has been disconnected for %s", name, away.Round(time.Second)))
		}
	}
	if failing := databaseFailing(); failing > maxDisconnected {
		down = append(down, fmt.Sprintf("the database has taken no message for %s", failing.Round(time.Second)))
	}
	if len(down) > 0 {
		slices.Sort(down)
		text := "down"
		if detailAllowed(r) {
			text = strings.Join(down, "\n")
		}
		http.Error(w, text, http.StatusServiceUnavailable)
		return
	}
	_, _ = io.WriteString(w, "ok\n")
}

var escapeLabel = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func label(name, value string) string {
	return name + `="` + escapeLabel.Replace(value) + `"`
}

// writeMetrics writes the counters in the Prometheus text format. Labels only
// ever hold a source, step id, module name or drop reason: nothing from a
// message.
func writeMetrics(w io.Writer, queued int, startedAt time.Time) {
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
		// A listener has no connection to count.
		if state.Listener {
			continue
		}
		connected[label("source", name)] = 0
		if !state.ConnectedAt.IsZero() {
			connected[label("source", name)] = 1
		}
	}
	filtered := map[string]uint64{}
	for key, n := range FilteredBy.Snapshot() {
		filtered[label("step", "s"+strconv.Itoa(key.Step))+","+label("module", key.Module)] = n
	}
	metric("source_connected", "gauge", connected)
	metric("received_total", "counter", labelled("source", Received.Snapshot()))
	metric("skipped_lines_total", "counter", single(BadLines.Load()))
	metric("dropped_total", "counter", labelled("reason", DroppedMessages.Snapshot()))
	metric("queue_dropped_total", "counter", single(QueueDrops.Load()))
	metric("database_failures_total", "counter", single(DatabaseFailures.Load()))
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
	// The kill switch's skips, and when the run began (0 before one has).
	metric("killed_total", "counter", single(receivers.KilledSends.Load()))
	started := uint64(0)
	if !startedAt.IsZero() {
		started = uint64(startedAt.Unix()) //nolint:gosec // a time after 1970
	}
	metric("run_started_seconds", "gauge", single(started))
}
