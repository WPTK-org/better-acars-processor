package main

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
)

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
	local := httpHandler(&messageFeed{}, func() int { return 0 }, true)
	for host, want := range map[string]int{
		"127.0.0.1:8080": 200, "localhost:8080": 200, "[::1]:8080": 200, "LocalHost": 200,
		"evil.example:8080": 403, "192.0.2.1:8080": 403, "": 403,
	} {
		if code, _ := get(t, local, host, "/healthz"); code != want {
			t.Errorf("Host %q: %d, want %d", host, code, want)
		}
	}
	open := httpHandler(&messageFeed{}, func() int { return 0 }, false)
	if code, _ := get(t, open, "box.lan", "/healthz"); code != 200 {
		t.Errorf("not loopback: %d", code)
	}
}

func TestHealth(t *testing.T) {
	resetStats(t)
	h := httpHandler(&messageFeed{}, func() int { return 0 }, false)
	check := func(want int, when string) {
		t.Helper()
		if code, body := get(t, h, "x", "/healthz"); code != want {
			t.Errorf("%s: %d %s, want %d", when, code, body, want)
		}
	}
	check(200, "no sources")
	sourceDisconnected("acars")
	check(200, "just started")
	long := time.Now().Add(-3 * time.Minute)
	sources.Store("acars", sourceState{since: long})
	check(503, "down for 3 minutes")
	sourceDisconnected("acars")
	check(503, "a further failure must not restart the clock")
	sourceConnected("acars")
	check(503, "connected, but nothing to show for it yet")
	sourceDelivered("acars")
	check(200, "a line")
	sourceDisconnected("acars")
	check(200, "the clock restarts after a connection that counted")
	sources.Store("acars", sourceState{since: long, connectedAt: time.Now().Add(-stableConnection)})
	check(200, "quiet but connected for a while")
	sourceDisconnected("acars")
	check(200, "a quiet connection counted too")
}

func TestMetrics(t *testing.T) {
	resetStats(t)
	sourceConnected("vdlm2")
	received.add("vdlm2")
	droppedMessages.add(`label "x`)
	filteredBy.add(stepModule{2, "BuiltinFilter"})
	sentTo.add("WebHookReceiver")
	_, body := get(t, httpHandler(&messageFeed{}, func() int { return 7 }, false), "x", "/metrics")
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
	useConfig(t, Config{Steps: []ProcessingStep{{Filter: FilterStep{Builtin: BuiltinFilter{TailCode: "N00001"}}}}})
	resetStats(t)
	feed := &messageFeed{}
	p := newPipeline(config.Steps, newStore())
	p.feed = feed
	slow, _ := feed.subscribe()
	for _, tail := range []string{"N00001", "N00002"} {
		m := ACARSMessage{AircraftTailCode: tail}
		p.process(APMessageQeueueItem{Message: &m, APMessage: m.Prepare()})
	}
	_, body := get(t, httpHandler(feed, func() int { return 0 }, false), "x", "/api/messages")
	var events []messageEvent
	if err := json.Unmarshal([]byte(body), &events); err != nil || len(events) != 2 {
		t.Fatalf("%v: %s", err, body)
	}
	if events[0].Outcome != "finished" || events[1].Outcome != "filtered" || events[1].Step != 1 || events[1].Filter != "BuiltinFilter" {
		t.Errorf("events %+v", events)
	}
	for range recentMessages + eventBacklog {
		feed.publish(APMessage{}, 0, "")
	}
	if len(feed.recent) != recentMessages || len(slow) != eventBacklog {
		t.Errorf("kept %d, waiting %d", len(feed.recent), len(slow))
	}
	for range maxEventClients - 1 {
		feed.subscribe()
	}
	if code, _ := get(t, httpHandler(feed, func() int { return 0 }, false), "x", "/events"); code != 503 {
		t.Errorf("client over the limit got %d", code)
	}
}

// The server has no login: no looked-up route is shown there.
func TestFeedHasNoRoute(t *testing.T) {
	feed := &messageFeed{}
	events, _ := feed.subscribe()
	feed.publish(APMessage{
		"ADSBdbAnnotator.Route.Destination.ICAOCode": "KAAA",
		"ADSBdbAnnotator.Route.Callsign":             "XX1",
		"AirframesAnnotator.Destination":             "KBBB",
		"ADSBdbAnnotator.Credit":                     "kept",
	}, 0, "")
	_, body := get(t, httpHandler(feed, func() int { return 0 }, false), "x", "/api/messages")
	for name, got := range map[string]string{"/api/messages": body, "/events": string(<-events)} {
		if strings.Contains(got, "Route.") || strings.Contains(got, "KBBB") || !strings.Contains(got, "kept") {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// Weather for the airport of an adsbdb route gives the destination away.
func TestFeedHasNoRouteWeather(t *testing.T) {
	adsbdb := []ProcessingStep{{Annotate: AnnotateStep{ADSBdb: ADSBdbAnnotator{Enabled: true}}}}
	for name, tc := range map[string]struct {
		steps  []ProcessingStep
		source any
		shown  bool
	}{
		"from the route":            {adsbdb, "ADSBdb route", false},
		"from the message":          {adsbdb, "message", true},
		"source removed":            {adsbdb, nil, false},
		"source removed, no adsbdb": {nil, nil, true},
	} {
		useConfig(t, Config{Steps: tc.steps})
		m := APMessage{"WeatherAnnotator.Station": "KAAA", "WeatherAnnotator.METAR": "KAAA 1", "Other": "kept"}
		if tc.source != nil {
			m["WeatherAnnotator.Source"] = tc.source
		}
		feed := &messageFeed{}
		feed.publish(m, 0, "")
		got := string(feed.recent[0])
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
	feed := &messageFeed{}
	served := make(chan struct{})
	go func() {
		defer close(served)
		serveHTTP(ctx, listener, httpHandler(feed, func() int { return 0 }, true))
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
	feed.publish(APMessage{"k": "made up"}, 0, "")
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
	resetStats(t)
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
	sources.Store("acars", sourceState{since: time.Now().Add(-3 * time.Minute)})
	if _, err := readSession(context.Background(), "acars", listener.Addr().String(), func([]byte) {}); err != nil {
		t.Fatal(err)
	}
	if code, body := get(t, httpHandler(&messageFeed{}, func() int { return 0 }, false), "x", "/healthz"); code != 503 {
		t.Errorf("%d %s, want 503", code, body)
	}
}

// HEAD gets the headers and takes none of the slots for clients.
func TestHeadEventsTakesNoSlot(t *testing.T) {
	feed := &messageFeed{}
	for range maxEventClients {
		feed.subscribe()
	}
	w := httptest.NewRecorder()
	httpHandler(feed, func() int { return 0 }, false).ServeHTTP(w, httptest.NewRequest(http.MethodHead, "/events", nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "text/event-stream" {
		t.Errorf("%d %v", w.Code, w.Header())
	}
}

// A dry run beside the running program carries on without the server.
func TestDryRunWithAddressInUse(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{HTTPServer: HTTPServerConfig{Address: taken.Addr().String()}}})
	old := dryRun
	t.Cleanup(func() { dryRun = old })
	dryRun = false
	if _, err := startHTTP(context.Background(), newMessageQueue(1)); err == nil {
		t.Error("a taken address did not stop a normal run")
	}
	dryRun = true
	if feed, err := startHTTP(context.Background(), newMessageQueue(1)); err != nil || feed != nil {
		t.Errorf("dry run: %v, %v", feed, err)
	}
}
