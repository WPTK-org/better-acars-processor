package app_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// handlerFor is the routes of a Host with a run that has this feed and queue
// depth.
func handlerFor(feed *app.MessageFeed, depth int, loopbackOnly bool) http.Handler {
	host := app.NewHost(app.HostOptions{})
	host.LoopbackOnly = loopbackOnly
	host.Attach(&app.Runner{Feed: feed, Depth: func() int { return depth }})
	return host.Handler()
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

func TestLoopbackRefusesOtherHosts(t *testing.T) {
	local := handlerFor(&app.MessageFeed{}, 0, true)
	for host, want := range map[string]int{
		"127.0.0.1:8080": 200, "localhost:8080": 200, "[::1]:8080": 200, "LocalHost": 200,
		"evil.example:8080": 403, "192.0.2.1:8080": 403, "": 403,
	} {
		if code, _ := get(t, local, host, "/healthz"); code != want {
			t.Errorf("Host %q: %d, want %d", host, code, want)
		}
	}
	open := handlerFor(&app.MessageFeed{}, 0, false)
	if code, _ := get(t, open, "box.lan", "/healthz"); code != 200 {
		t.Errorf("not loopback: %d", code)
	}
}

func TestHealth(t *testing.T) {
	testutil.ResetStats(t)
	h := handlerFor(&app.MessageFeed{}, 0, false)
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
	_, body := get(t, handlerFor(&app.MessageFeed{}, 7, false), "x", "/metrics")
	for _, want := range []string{
		`acars_processor_source_connected{source="vdlm2"} 1`,
		`acars_processor_received_total{source="vdlm2"} 1`,
		`acars_processor_dropped_total{reason="label \"x"} 1`,
		`acars_processor_filtered_total{step="2",module="BuiltinFilter"} 1`,
		`acars_processor_sent_total{module="WebHookReceiver"} 1`,
		"acars_processor_queue_depth 7",
		"acars_processor_skipped_lines_total 0",
		"acars_processor_queue_dropped_total 0",
	} {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("lacks %q:\n%s", want, body)
		}
	}
}

// The pipeline's outcome reaches the recent messages, which are limited, and a
// client that does not read never holds up publishing.
func TestFeed(t *testing.T) {
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{TailCode: "N00001"}}}}})
	testutil.ResetStats(t)
	feed := &app.MessageFeed{}
	p := app.NewPipeline(config.Active.Steps, core.NewStore())
	p.Feed = feed
	slow, _ := feed.Subscribe()
	for _, tail := range []string{"N00001", "N00002"} {
		m := core.ACARSMessage{AircraftTailCode: tail}
		p.Process(core.APMessageQeueueItem{Message: &m, APMessage: m.Prepare()})
	}
	_, body := get(t, handlerFor(feed, 0, false), "x", "/api/messages")
	var events []app.MessageEvent
	if err := json.Unmarshal([]byte(body), &events); err != nil || len(events) != 2 {
		t.Fatalf("%v: %s", err, body)
	}
	if events[0].Outcome != "finished" || events[1].Outcome != "filtered" || events[1].Step != 1 || events[1].Filter != "BuiltinFilter" {
		t.Errorf("events %+v", events)
	}
	for range app.RecentMessages + app.EventBacklog {
		feed.Publish(core.APMessage{}, 0, "")
	}
	if len(feed.Recent) != app.RecentMessages || len(slow) != app.EventBacklog {
		t.Errorf("kept %d, waiting %d", len(feed.Recent), len(slow))
	}
	for range app.MaxEventClients - 1 {
		feed.Subscribe()
	}
	if code, _ := get(t, handlerFor(feed, 0, false), "x", "/events"); code != 503 {
		t.Errorf("client over the limit got %d", code)
	}
}

// The server has no login: no looked-up route is shown there.
func TestFeedHasNoRoute(t *testing.T) {
	feed := &app.MessageFeed{}
	events, _ := feed.Subscribe()
	feed.Publish(core.APMessage{
		"ADSBdbAnnotator.Route.Destination.ICAOCode": "KAAA",
		"ADSBdbAnnotator.Route.Callsign":             "XX1",
		"AirframesAnnotator.Destination":             "KBBB",
		"ADSBdbAnnotator.Credit":                     "kept",
	}, 0, "")
	_, body := get(t, handlerFor(feed, 0, false), "x", "/api/messages")
	for name, got := range map[string]string{"/api/messages": body, "/events": string(<-events)} {
		if strings.Contains(got, "Route.") || strings.Contains(got, "KBBB") || !strings.Contains(got, "kept") {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// Weather for the airport of an adsbdb route gives the destination away.
func TestFeedHasNoRouteWeather(t *testing.T) {
	adsbdb := []config.ProcessingStep{{Annotate: annotators.AnnotateStep{ADSBdb: annotators.ADSBdbAnnotator{Enabled: true}}}}
	for name, tc := range map[string]struct {
		steps  []config.ProcessingStep
		source any
		shown  bool
	}{
		"from the route":            {adsbdb, "ADSBdb route", false},
		"from the message":          {adsbdb, "message", true},
		"source removed":            {adsbdb, nil, false},
		"source removed, no adsbdb": {nil, nil, true},
	} {
		testutil.UseConfig(t, config.Config{Steps: tc.steps})
		m := core.APMessage{"WeatherAnnotator.Station": "KAAA", "WeatherAnnotator.METAR": "KAAA 1", "Other": "kept"}
		if tc.source != nil {
			m["WeatherAnnotator.Source"] = tc.source
		}
		feed := &app.MessageFeed{}
		feed.Publish(m, 0, "")
		got := string(feed.Recent[0])
		if strings.Contains(got, "KAAA") != tc.shown || !strings.Contains(got, "kept") {
			t.Errorf("%s: %s", name, got)
		}
		// Receivers still get it.
		if m["WeatherAnnotator.METAR"] != "KAAA 1" {
			t.Errorf("%s: the message was changed", name)
		}
	}
}

// Events are streamed, and a stop ends the stream and the server.
func TestEventsAndShutdown(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	feed := &app.MessageFeed{}
	served := make(chan struct{})
	go func() {
		defer close(served)
		app.ServeHTTP(ctx, listener, handlerFor(feed, 0, true))
	}()
	client := &http.Client{Transport: &http.Transport{}}
	defer client.CloseIdleConnections()
	resp, err := client.Get("http://" + listener.Addr().String() + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body := bufio.NewReader(resp.Body)
	// The first line shows the client is subscribed.
	if line, err := body.ReadString('\n'); err != nil || line != ": connected\n" {
		t.Fatalf("%q %v", line, err)
	}
	feed.Publish(core.APMessage{"k": "made up"}, 0, "")
	for {
		line, err := body.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "data: ") {
			if !strings.Contains(line, `"made up"`) {
				t.Errorf("event %q", line)
			}
			break
		}
	}
	stop()
	if _, err := io.ReadAll(body); err != nil {
		t.Logf("stream ended with %v", err)
	}
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not stop")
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
	if code, body := get(t, handlerFor(&app.MessageFeed{}, 0, false), "x", "/healthz"); code != 503 {
		t.Errorf("%d %s, want 503", code, body)
	}
}

// HEAD gets the headers and takes none of the slots for clients.
func TestHeadEventsTakesNoSlot(t *testing.T) {
	feed := &app.MessageFeed{}
	for range app.MaxEventClients {
		feed.Subscribe()
	}
	w := httptest.NewRecorder()
	handlerFor(feed, 0, false).ServeHTTP(w, httptest.NewRequest(http.MethodHead, "/events", nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "text/event-stream" {
		t.Errorf("%d %v", w.Code, w.Header())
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
	host := app.NewHost(app.HostOptions{Listen: taken.Addr().String()})
	if err := host.Serve(); err == nil {
		host.Close()
		t.Error("a taken address did not stop the server")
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
	_, body := get(t, app.HTTPHandler(&app.MessageFeed{}, func() int { return 0 }, false), "x", "/metrics")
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
