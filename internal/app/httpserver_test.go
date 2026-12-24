package app_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// handlerFor is the routes of a Host with a run that has this queue
// depth, for a client that is signed in and uses the name "x".
func handlerFor(t *testing.T, depth int) http.Handler {
	t.Helper()
	host := newHost(t, app.HostOptions{ConfigDir: t.TempDir()})
	if err := host.Auth().SetAllowedHosts([]string{"x"}); err != nil {
		t.Fatal(err)
	}
	host.Attach(&app.Runner{Depth: func() int { return depth }})
	cookie := host.TestSession()
	handler := host.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.AddCookie(cookie)
		handler.ServeHTTP(w, r)
	})
}

func get(t *testing.T, h http.Handler, host, path string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Host = host
	h.ServeHTTP(w, r)
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("%s: a CORS header", path)
	}
	return w.Code, w.Body.String()
}

func TestHealth(t *testing.T) {
	testutil.ResetStats(t)
	h := handlerFor(t, 0)
	check := func(want int, when string) {
		t.Helper()
		if code, body := get(t, h, "x", "/healthz"); code != want {
			t.Errorf("%s: %d %s, want %d", when, code, body, want)
		}
	}
	check(200, "no sources")
	app.SourceDisconnected("acars")
	check(200, "just started")
	long := time.Now().Add(-3 * time.Minute)
	app.Sources.Store("acars", app.SourceState{Since: long})
	check(503, "down for 3 minutes")
	app.SourceDisconnected("acars")
	check(503, "a further failure must not restart the clock")
	app.SourceConnected("acars")
	check(503, "connected, but nothing to show for it yet")
	app.SourceDelivered("acars")
	check(200, "a line")
	app.SourceDisconnected("acars")
	check(200, "the clock restarts after a connection that counted")
	app.Sources.Store("acars", app.SourceState{Since: long, ConnectedAt: time.Now().Add(-app.StableConnection)})
	check(200, "quiet but connected for a while")
	app.SourceDisconnected("acars")
	check(200, "a quiet connection counted too")
}

func TestMetrics(t *testing.T) {
	testutil.ResetStats(t)
	app.SourceConnected("vdlm2")
	app.Received.Add("vdlm2")
	app.DroppedMessages.Add(`label "x`)
	app.FilteredBy.Add(app.StepModule{Step: 2, Module: "BuiltinFilter"})
	core.SentTo.Add("WebHookReceiver")
	_, body := get(t, handlerFor(t, 7), "x", "/metrics")
	for _, want := range []string{
		`acars_processor_source_connected{source="vdlm2"} 1`,
		`acars_processor_received_total{source="vdlm2"} 1`,
		`acars_processor_dropped_total{reason="label \"x"} 1`,
		`acars_processor_filtered_total{step="s2",module="BuiltinFilter"} 1`,
		`acars_processor_sent_total{module="WebHookReceiver"} 1`,
		"acars_processor_queue_depth 7",
		"acars_processor_skipped_lines_total 0",
		"acars_processor_queue_dropped_total 0",
		"acars_processor_database_failures_total 0",
	} {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("lacks %q:\n%s", want, body)
		}
	}
}

// The guide promises these names for all of 3.x.
func TestMetricsAreThoseOfTheGuide(t *testing.T) {
	testutil.ResetStats(t)
	_, body := get(t, handlerFor(t, 0), "x", "/metrics")
	var served []string
	for _, m := range regexp.MustCompile(`(?m)^# TYPE acars_processor_(\w+) (\w+)$`).FindAllStringSubmatch(body, -1) {
		served = append(served, m[1]+" "+m[2])
	}
	guide, err := os.ReadFile("../../docs/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	var listed []string
	for _, m := range regexp.MustCompile("(?m)^\\| `acars_processor_(\\w+)` \\| (\\w+) \\|").FindAllStringSubmatch(string(guide), -1) {
		listed = append(listed, m[1]+" "+m[2])
	}
	slices.Sort(served)
	slices.Sort(listed)
	if !slices.Equal(served, listed) {
		t.Errorf("/metrics has\n%q\nand docs/configuration.md lists\n%q", served, listed)
	}
}

// A port proxy with nothing behind it accepts and closes. That must not restart
// the disconnect clock for ever.
func TestHealthWithAcceptAndClose(t *testing.T) {
	testutil.ResetStats(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	go func() {
		if conn, err := listener.Accept(); err == nil {
			_ = conn.Close()
		}
	}()
	app.Sources.Store("acars", app.SourceState{Since: time.Now().Add(-3 * time.Minute)})
	if _, err := app.ReadSession(context.Background(), "acars", listener.Addr().String(), func([]byte) {}); err != nil {
		t.Fatal(err)
	}
	if code, body := get(t, handlerFor(t, 0), "x", "/healthz"); code != 503 {
		t.Errorf("%d %s, want 503", code, body)
	}
}

// An address that is taken stops the server from starting, which the program
// answers with an exit, or in a dry run beside the running program, by going on
// without it.
func TestServeAddressInUse(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	host := newHost(t, app.HostOptions{Listen: taken.Addr().String()})
	if err := host.Serve(); err == nil {
		t.Error("a taken address did not stop the server")
	}
}

// What the web server says of itself, such as a panic in a route, is in the
// program's log, which -log and a Windows service keep.
func TestServerErrorsAreInTheLog(t *testing.T) {
	logs := testutil.CaptureLogs(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.ServeHTTP(ctx, listener, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("made-up fault") }))
	}()
	if reply, err := http.Get("http://" + listener.Addr().String()); err == nil {
		_ = reply.Body.Close()
		t.Errorf("status %d, want a cut connection", reply.StatusCode)
	}
	stop()
	<-done
	if got := logs.String(); !strings.Contains(got, "level=error") || !strings.Contains(got, "made-up fault") {
		t.Errorf("the log has %q", got)
	}
}

// The counts of each step, made from the traces, are in /metrics by step id.
func TestMetricsStepSeries(t *testing.T) {
	server := testutil.NewFakeServer(t)
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{
		{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{TailCode: "N00001"}}},
		{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: server.URL, PayloadGoTemplate: "x"}}},
	}})
	testutil.ResetStats(t)
	state := core.NewStore()
	defer state.Close()
	p := app.NewPipeline(config.Active.Steps, state)
	p.Records = app.NewRecordStore(time.Now())
	for _, tail := range []string{"N00001", "N00002"} {
		m := testutil.DecodeACARS(t, `{"timestamp":1760000000,"label":"H1","tail":"`+tail+`","text":"MADE UP"}`)
		p.Process(core.NewItem(&m))
	}
	_, body := get(t, handlerFor(t, 0), "x", "/metrics")
	for _, want := range []string{
		`acars_processor_step_reached_total{step="s1"} 2`,
		`acars_processor_step_filtered_total{step="s1"} 1`,
		`acars_processor_step_reached_total{step="s2"} 1`,
		`acars_processor_step_sent_total{step="s2"} 1`,
		`acars_processor_send_tries_total{step="s2"} 1`,
	} {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("lacks %q:\n%s", want, body)
		}
	}
}
