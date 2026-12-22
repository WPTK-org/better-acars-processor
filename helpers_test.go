package main

// Shared test helpers. No test in this package may reach the internet:
// TestMain replaces the default HTTP transport with one that only lets
// loopback requests through.

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/newrelic/newrelic-telemetry-sdk-go/telemetry"
	log "github.com/sirupsen/logrus"
	"go.uber.org/goleak"
)

// Run `go test -update` to rewrite the golden files, then read the diff.
var update = flag.Bool("update", false, "rewrite golden files in testdata")

type guardTransport struct{ loopback http.RoundTripper }

func (g guardTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Hostname()
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return g.loopback.RoundTrip(r)
	}
	return nil, fmt.Errorf("tests must not reach the internet, tried %s", host)
}

func TestMain(m *testing.M) {
	http.DefaultTransport = guardTransport{loopback: http.DefaultTransport}
	flag.Parse()
	if !testing.Verbose() {
		log.SetOutput(io.Discard)
	}
	// Fails the run if a test leaves a goroutine behind.
	// The decoder's regular expression timeouts run a clock, which ends by
	// itself some seconds after the last match.
	goleak.VerifyTestMain(m, goleak.IgnoreAnyFunction("github.com/dlclark/regexp2/v2.runClock"))
}

// useConfig replaces the global config for one test.
func useConfig(t testing.TB, c Config) {
	t.Helper()
	old := config
	config = c
	applyDefaults(&config) // as a loaded config has them
	t.Cleanup(func() { config = old })
}

// openDB points the global db at the SQLite database at path through
// InitSQLite, as the program does. An empty path means in-memory.
func openDB(t testing.TB, path string) {
	t.Helper()
	oldConfig, oldDB, oldPath := config, db, sqlitePath
	t.Cleanup(func() { config, db, sqlitePath = oldConfig, oldDB, oldPath })
	Settings.Database = ACARSProcessorDatabaseConfig{
		Enabled:            path != "",
		Type:               "sqlite",
		SQLiteDatabasePath: path,
	}
	if err := InitSQLite(); err != nil {
		t.Fatalf("InitSQLite(%q): %s", path, err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	// Runs before the restore above, and before TempDir removal.
	t.Cleanup(func() {
		if err := sqlDB.Close(); err != nil {
			t.Error(err)
		}
	})
}

// newTestDB gives the test an empty in-memory database with the schema.
func newTestDB(t testing.TB) {
	t.Helper()
	openDB(t, "")
	if err := db.AutoMigrate(ACARSMessage{}, VDLM2Message{}); err != nil {
		t.Fatal(err)
	}
}

type fakeRequest struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Body   string
}

// fakeServer records every request it receives. It replies 200 and "{}"
// unless respond is set.
type fakeServer struct {
	*httptest.Server
	respond  http.HandlerFunc
	requests chan fakeRequest

	mu   sync.Mutex
	seen []fakeRequest
}

func newFakeServer(t testing.TB) *fakeServer {
	t.Helper()
	f := &fakeServer{requests: make(chan fakeRequest, 100)}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		req := fakeRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Header: r.Header.Clone(), Body: string(body)}
		f.mu.Lock()
		f.seen = append(f.seen, req)
		f.mu.Unlock()
		select {
		case f.requests <- req:
		default:
		}
		if f.respond != nil {
			f.respond(w, r)
			return
		}
		_, _ = io.WriteString(w, "{}")
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeServer) all() []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRequest(nil), f.seen...)
}

func decodeACARS(t testing.TB, data string) (m ACARSMessage) {
	t.Helper()
	if err := json.Unmarshal([]byte(data), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func decodeVDLM2(t testing.TB, data string) (m VDLM2Message) {
	t.Helper()
	if err := json.Unmarshal([]byte(data), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func readFile(t testing.TB, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// samples returns the input files in testdata/<kind>, without golden files.
func samples(t testing.TB, kind string) (paths []string) {
	t.Helper()
	all, err := filepath.Glob(filepath.Join("testdata", kind, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if !strings.HasSuffix(p, ".golden.json") {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		t.Fatalf("no samples in testdata/%s", kind)
	}
	return paths
}

// compareGolden compares got, as indented JSON, with the golden file.
func compareGolden(t testing.TB, golden string, got any) {
	t.Helper()
	b, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	if *update {
		if err := os.WriteFile(golden, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want := strings.ReplaceAll(readFile(t, golden), "\r\n", "\n")
	if string(b) != want {
		t.Errorf("%s differs, got:\n%s", golden, b)
	}
}

// writeLines is a file holding the lines, for a replay.
func writeLines(t testing.TB, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "saved.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// compiledPattern compiles a regex as loading the config does.
func compiledPattern(t *testing.T, pattern string) {
	t.Helper()
	if CompiledRegexes[pattern] == nil {
		CompiledRegexes[pattern] = regexp.MustCompile(pattern)
		t.Cleanup(func() { delete(CompiledRegexes, pattern) })
	}
}

// answers is a fake ADS-B service that answers every request the same way.
func answers(t *testing.T, status int, body string) *fakeServer {
	t.Helper()
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
	return f
}

func adsbdbServer(t *testing.T) *fakeServer {
	t.Helper()
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/aircraft/N00001":
			_, _ = w.Write([]byte(madeUpAircraft))
		case "/v0/callsign/DAL42":
			_, _ = w.Write([]byte(madeUpRoute))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"response":"unknown"}`))
		}
	}
	return f
}

func flightMessage(tail, flight string) APMessage {
	m := receivedMessage()
	m[ACARSProcessorPrefix+"TailCode"] = tail
	m[ACARSProcessorPrefix+"FlightNumber"] = flight
	return m
}

// annotation is a full reply, with the given summary.
func annotation(summary string) string {
	b, err := json.Marshal(map[string]any{
		"model_feedback": "done", "processed_number": 250, "processed_text": "made up",
		"question_answer": true, "summary": summary, "explanation": "why", "translation": "",
		"extracted": map[string]any{"origin": "KATL", "destination": "KSFO", "runway": "28L", "gate": "", "estimated_arrival": "1830"},
	})
	if err != nil {
		panic(err)
	}
	return string(b)
}

func llmAnnotator(url string) LLMAnnotator {
	return LLMAnnotator{LLMEndpoint: LLMEndpoint{URL: url + "/v1", Model: "made-up", UserPrompt: "Explain it."}}
}

// annotate runs an annotator against a service that knows the aircraft and
// returns only what the annotator added.
func annotate(t *testing.T, a Annotator, body string) APMessage {
	t.Helper()
	f := serveJSON(t, body)
	pointADSBAt(t, f)
	if tar1090, ok := a.(Tar1090Annotator); ok {
		tar1090.URL = f.URL
		a = tar1090
	}
	m, err := a.Annotate(newStore(), receivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	for key := range receivedMessage() {
		delete(m, key)
	}
	return m
}

// pointADSBAt sends ADS-B Exchange lookups to a fake server.
func pointADSBAt(t *testing.T, f *fakeServer) {
	t.Helper()
	old := adsbapiv2
	adsbapiv2 = f.URL + "/v2/%s"
	t.Cleanup(func() { adsbapiv2 = old })
}

// serveJSON is a fake server that answers every request with body.
func serveJSON(t *testing.T, body string) *fakeServer {
	t.Helper()
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }
	return f
}

// loadConfig runs LoadConfig on one file, starting from an empty config.
func loadConfig(t *testing.T, path string) Config {
	t.Helper()
	useConfig(t, Config{})
	oldPath, oldRegexes := configFilePath, CompiledRegexes
	t.Cleanup(func() { configFilePath, CompiledRegexes = oldPath, oldRegexes })
	configFilePath, CompiledRegexes = path, PrecompiledRegex{}
	if _, err := LoadConfig(); err != nil {
		t.Fatal(err)
	}
	return config
}

// copyFixtureDB copies testdata/v2.0.3.db, a database written by the upstream
// v2.0.3 program (CGO SQLite) from made-up messages. It holds 5 ACARS and 3
// VDLM2 rows; 2 ACARS and 1 VDLM2 rows were never processed.
func copyFixtureDB(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "v2.0.3.db"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "messages.db")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// containing reports whether one of the messages contains part.
func containing(messages []string, part string) bool {
	return slices.ContainsFunc(messages, func(m string) bool { return strings.Contains(m, part) })
}

// writeConfig writes a config file and returns its path.
func writeConfig(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func delayedWebhook(url, delay string) ReceiverStep {
	return ReceiverStep{Webhook: WebHookReceiver{URL: url, Method: "POST",
		PublicationDelay:  PublicationDelay{Delay: delay},
		PayloadGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}`}}
}

// message builds a made-up message. Empty values are left out, as they would be
// by a SelectedFields list.
func message(icao, tail, label, number, text string) APMessage {
	m := APMessage{}
	for key, value := range map[string]string{
		"ICAO": icao, "TailCode": tail, "Label": label, "MessageNumber": number, "MessageText": text,
	} {
		if value != "" {
			m[ACARSProcessorPrefix+key] = value
		}
	}
	return m
}

// at is a made-up message with a decoded position.
func at(tail string, latitude, longitude float64) APMessage {
	m := message("", tail, "H1", "", "MADE UP")
	addPosition(m, newPosition(latitude, longitude, "test"))
	return m
}

func geofence(mode string, zones ...GeofenceZone) GeofenceFilter {
	return GeofenceFilter{Mode: mode, Zones: zones, memory: newZoneMemory()}
}

// Made-up places: a circle of 10 NM and a square around 40,-75.
var (
	testCircle = GeofenceZone{Name: "field", Center: "40,-75", RadiusNm: 10}
	testSquare = GeofenceZone{Name: "box", Polygon: []string{"41,-76", "41,-74", "39,-74", "39,-76"}}
	// Crosses the antimeridian.
	testPacific = GeofenceZone{Name: "pacific", Polygon: []string{"1,179", "1,-179", "-1,-179", "-1,179"}}
)

type filterCase struct {
	filter BuiltinFilter
	m      APMessage
	want   bool // true when the message is filtered out
}

func checkFilters(t *testing.T, cases map[string]filterCase) {
	t.Helper()
	for name, test := range cases {
		got, reason, err := test.filter.Filter(nil, test.m)
		if err != nil {
			t.Errorf("%s: %s", name, err)
		}
		if got != test.want {
			t.Errorf("%s: filtered = %t (%s), want %t", name, got, reason, test.want)
		}
	}
}

func restoreLogLevel(t *testing.T) {
	level := log.GetLevel()
	t.Cleanup(func() { log.SetLevel(level) })
}

func captureLogs(t *testing.T) *strings.Builder {
	t.Helper()
	b := &strings.Builder{}
	out, level := log.StandardLogger().Out, log.GetLevel()
	log.SetOutput(b)
	log.SetLevel(log.DebugLevel)
	t.Cleanup(func() { log.SetOutput(out); log.SetLevel(level) })
	return b
}

// useNewRelicAt sends New Relic events to a fake server.
func useNewRelicAt(t *testing.T, url string) {
	t.Helper()
	old := newRelicOptions
	newRelicOptions = []func(*telemetry.Config){telemetry.ConfigEventsURLOverride(url + "/events")}
	t.Cleanup(func() { newRelicOptions = old })
}

// useShutdownContext replaces the shutdown context for one test and returns
// the function that "stops the program".
func useShutdownContext(t *testing.T) context.CancelFunc {
	t.Helper()
	old := shutdownContext
	ctx, cancel := context.WithCancel(context.Background())
	shutdownContext = ctx
	t.Cleanup(func() { shutdownContext = old; cancel() })
	return cancel
}

func loadWarnings(t *testing.T, contents string) (Config, []string) {
	t.Helper()
	useConfig(t, Config{})
	oldPath, oldRegexes := configFilePath, CompiledRegexes
	t.Cleanup(func() { configFilePath, CompiledRegexes = oldPath, oldRegexes })
	configFilePath, CompiledRegexes = writeConfig(t, contents), PrecompiledRegex{}
	warnings, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	return config, warnings
}

func chatReply(content, finish string, tokens int) string {
	b, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"finish_reason": finish, "message": map[string]any{"role": "assistant", "content": content}}},
		"usage":   map[string]any{"total_tokens": tokens},
	})
	if err != nil {
		panic(err)
	}
	return string(b)
}

// fakeModel answers chat requests with content, as the OpenAI API does.
func fakeModel(t testing.TB, content string) *fakeServer {
	t.Helper()
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, chatReply(content, "stop", 100))
	}
	return f
}

// llmEnv is a config, a usage table and the modules' state for one test.
func llmEnv(t testing.TB, settings LLMSettings) *store {
	t.Helper()
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{LLM: settings}})
	usageDB(t, "")
	s := newStore()
	t.Cleanup(s.close)
	return s
}

func llmFilter(url string) LLMFilter {
	return LLMFilter{LLMEndpoint: LLMEndpoint{URL: url + "/v1", Model: "made-up", UserPrompt: "Is it about coffee?"}}
}

const (
	yes = `{"interesting": true, "score": 80, "category": "crew", "reason": "a person wrote it"}`
	no  = `{"interesting": false, "score": 5, "category": "routine", "reason": "automatic report"}`
)

func sentChat(t testing.TB, r fakeRequest) (c chatRequest) {
	t.Helper()
	if err := json.Unmarshal([]byte(r.Body), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// chatRequest is what a module sent.
type chatRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
	ReasoningEffort     string         `json:"reasoning_effort"`
	Temperature         *float64       `json:"temperature"`
	MaxCompletionTokens int            `json:"max_completion_tokens"`
	ResponseFormat      map[string]any `json:"response_format"`
}

func assertHidden(t *testing.T, text, sent string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(strings.ToUpper(sent), strings.ToUpper(secret)) {
			t.Errorf("%q: %q was sent: %q", text, secret, sent)
		}
	}
}

// sentText is the text a public webhook is sent for m after redaction.
func sentText(t *testing.T, m *ACARSMessage, redact RedactStep, before ...ProcessingStep) string {
	t.Helper()
	network := newFakeServer(t)
	steps := append(before, ProcessingStep{Redact: redact, Send: ReceiverStep{Webhook: WebHookReceiver{
		PublicPosting: PublicPosting{Public: true}, URL: network.URL, Method: "POST",
		PayloadGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}`,
	}}})
	s := newStore()
	defer s.close()
	newPipeline(steps, s).process(APMessageQeueueItem{Message: m, APMessage: m.Prepare()})
	return onlyRequest(t, network).Body
}

// fakePlanespotters answers photo lookups and records the paths asked for.
func fakePlanespotters(t *testing.T, status int, body string) *[]string {
	t.Helper()
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	asked := &[]string{}
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != "api.planespotters.net" {
			return old.RoundTrip(r)
		}
		*asked = append(*asked, r.URL.EscapedPath())
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	return asked
}

const onePhoto = `{"photos":[{"thumbnail_large":{"src":"https://example.invalid/thumb.jpg"},"link":"https://example.invalid/photo"}]}`

func decodeDiscord(t *testing.T, body string) (m DiscordWebhookMessage) {
	t.Helper()
	// With a file attached, the message is the form's payload_json.
	if first, _, isForm := strings.Cut(body, "\r\n"); isForm && strings.HasPrefix(first, "--") {
		form, err := multipart.NewReader(strings.NewReader(body), first[2:]).ReadForm(1 << 20)
		if err != nil {
			t.Fatal(err)
		}
		body = form.Value["payload_json"][0]
	}
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("%s: %s", err, body)
	}
	return m
}

func textMessage(text string) APMessage {
	return APMessage{ACARSProcessorPrefix + "MessageText": text}
}

func newFakeBroker(t *testing.T) *fakeBroker {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &fakeBroker{
		address:    "mqtt://" + listener.Addr().String(),
		connects:   make(chan brokerConnect, 10),
		published:  make(chan brokerPublish, 100),
		subscribed: make(chan string, 10),
	}
	var running sync.WaitGroup
	running.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			b.lock.Lock()
			b.conns = append(b.conns, conn)
			b.lock.Unlock()
			running.Go(func() { b.serve(conn) })
		}
	})
	t.Cleanup(func() {
		_ = listener.Close()
		b.lock.Lock()
		for _, c := range b.conns {
			_ = c.Close()
		}
		b.lock.Unlock()
		running.Wait()
	})
	return b
}

// fakeBroker answers MQTT 3.1.1 clients and passes on what it was sent.
type fakeBroker struct {
	address    string
	connects   chan brokerConnect
	published  chan brokerPublish
	subscribed chan string
	lock       sync.Mutex // the writes and conns
	conns      []net.Conn
}

func (b *fakeBroker) write(conn net.Conn, p ...byte) {
	b.lock.Lock()
	defer b.lock.Unlock()
	_, _ = conn.Write(p)
}

// latest is the connection made last.
func (b *fakeBroker) latest() net.Conn {
	b.lock.Lock()
	defer b.lock.Unlock()
	return b.conns[len(b.conns)-1]
}

func (b *fakeBroker) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	for {
		header, err := r.ReadByte()
		if err != nil {
			return
		}
		// MQTT writes the length as Go writes an unsigned varint.
		length, err := binary.ReadUvarint(r)
		if err != nil {
			return
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(r, body); err != nil {
			return
		}
		switch header >> 4 {
		case mqttConnect:
			field(&body) // the protocol's name
			flags := body[1]
			body = body[4:]
			field(&body) // the client ID
			c := brokerConnect{willRetain: flags&0x20 != 0}
			if flags&0x04 != 0 {
				c.willTopic, c.willMessage = field(&body), field(&body)
			}
			if flags&0x80 != 0 {
				c.username = field(&body)
			}
			if flags&0x40 != 0 {
				c.password = field(&body)
			}
			b.connects <- c
			b.write(conn, 0x20, 2, 0, 0)
		case mqttPublish:
			p := brokerPublish{QoS: header >> 1 & 3, Retain: header&1 != 0, Topic: field(&body)}
			if p.QoS == 1 {
				id := body[:2]
				body = body[2:]
				b.write(conn, 0x40, 2, id[0], id[1])
			}
			p.Payload = body
			b.published <- p
		case mqttSubscribe:
			id := body[:2]
			body = body[2:]
			topic := field(&body)
			b.write(conn, 0x90, 3, id[0], id[1], 0)
			b.subscribed <- topic
		case mqttPingReq:
			b.write(conn, 0xd0, 0)
		case mqttDisconnect:
			return
		}
	}
}

// say publishes to the client, at QoS 0 and in under 128 bytes.
func (b *fakeBroker) say(topic, payload string) {
	p := []byte{0x30, byte(2 + len(topic) + len(payload)), 0, byte(len(topic))}
	b.write(b.latest(), append(append(p, topic...), payload...)...)
}

// next is the next publication, which must be on topic.
func (b *fakeBroker) next(t *testing.T, topic string) brokerPublish {
	t.Helper()
	select {
	case p := <-b.published:
		if p.Topic != topic {
			t.Fatalf("published to %s, want %s", p.Topic, topic)
		}
		return p
	case <-time.After(5 * time.Second):
		t.Fatalf("nothing published to %s", topic)
		return brokerPublish{}
	}
}

type brokerPublish struct {
	Topic   string
	Payload []byte
	QoS     byte
	Retain  bool
}

// discordPayloadOf sends message and returns what Discord was given.
func discordPayloadOf(t *testing.T, d DiscordReceiver, message APMessage) DiscordWebhookMessage {
	t.Helper()
	f := newFakeServer(t)
	d.URL = f.URL
	if err := send(d, newStore(), message); err != nil {
		t.Fatal(err)
	}
	r := onlyRequest(t, f)
	if r.Method != http.MethodPost {
		t.Errorf("method = %s", r.Method)
	}
	if got := r.Header.Get("Content-Type"); got != "application/json" && !strings.HasPrefix(got, "multipart/form-data;") {
		t.Errorf("Content-Type = %q", got)
	}
	if got := r.Header.Get("User-Agent"); got != WebhookUserAgent {
		t.Errorf("User-Agent = %q", got)
	}
	return decodeDiscord(t, r.Body)
}

// downURL is a loopback URL with nothing listening on it.
func downURL(t *testing.T) string {
	f := newFakeServer(t)
	f.Close()
	return f.URL
}

func onlyRequest(t *testing.T, f *fakeServer) fakeRequest {
	t.Helper()
	got := f.all()
	if len(got) != 1 {
		t.Fatalf("%d requests, want 1", len(got))
	}
	return got[0]
}

// receivedMessage is what every receiver test sends.
func receivedMessage() APMessage {
	return APMessage{
		ACARSProcessorPrefix + "TailCode":      "N00001",
		ACARSProcessorPrefix + "MessageText":   "MADE UP MESSAGE",
		ACARSProcessorPrefix + "FlightNumber":  "XX0001",
		ACARSProcessorPrefix + "ThumbnailLink": "https://example.invalid/thumb.jpg",
	}
}

// send sends m to one receiver, without the step around it.
func send(r Receiver, s *store, m APMessage) error {
	_, err := r.Send(s, Delivery{Message: m})
	return err
}

func assertNoSecrets(t *testing.T, what, sent string) {
	t.Helper()
	upper := strings.ToUpper(sent)
	for _, secret := range secretsOfTheMessage {
		if strings.Contains(upper, strings.ToUpper(secret)) {
			t.Errorf("%s has %q: %s", what, secret, sent)
		}
	}
}

// A message with something of each kind that must not get out.
func sensitiveMessage() APMessage {
	m := ACARSMessage{
		AircraftTailCode: ".N123AB", FlightNumber: "XY0042", ICAO: "ABC123", Label: "5Z", Timestamp: 1_700_000_000,
		FrequencyMHz: 131.55, StationID: "MADE-UP-STATION", MessageNumber: "M01A",
		MessageText: "CAPT JONES EMP 123456 ON XY42 N123AB CALL 555-123-4567 OR A.B@EXAMPLE.COM",
		Libacars:    `{"arinc622":{"secret":"SECRETDECODE"}}`,
	}.Prepare()
	m["Tar1090Annotator.Registration"] = "N123AB"
	m["Tar1090Annotator.Tar1090Link"] = "http://example.invalid/?icao=abc123"
	m[ACARSProcessorPrefix+"AircraftLatitude"] = 35.5
	m[ACARSProcessorPrefix+"ThumbnailLink"] = "https://example.invalid/N123AB.jpg"
	return m
}

// noRetryWait makes retries immediate for one test.
func noRetryWait(t *testing.T) {
	t.Helper()
	old := retryDelays
	retryDelays = [len(old)]time.Duration{}
	t.Cleanup(func() { retryDelays = old })
}

// pending tells whether a send failed in a way worth trying again later.
func pending(err error) bool {
	var p *pendingError
	return errors.As(err, &p)
}

// resetStats starts the counters over for one test.
func resetStats(t testing.TB) {
	t.Helper()
	reset := func() {
		for _, m := range []interface{ Clear() }{&received.m, &filteredBy.m, &sentTo.m, &sendFailures.m, &wouldSend.m, &droppedMessages.m} {
			m.Clear()
		}
		sources.Clear()
		finished.Store(0)
		panics.Store(0)
		badLines.Store(0)
		queueDrops.Store(0)
		llmRequests.Store(0)
		llmCacheHits.Store(0)
		llmFailures.Store(0)
		llmSkipped.Store(0)
	}
	reset()
	t.Cleanup(reset)
}

// fix is a made-up message with a position, received seconds after a start.
func fix(tail string, seconds int, latitude, longitude float64) APMessage {
	m := at(tail, latitude, longitude)
	m[ACARSProcessorPrefix+"UnixTimestampMs"] = time.Date(2026, 1, 1, 0, 0, seconds, 0, time.UTC).UnixMilli()
	return m
}

func getTrack(t *testing.T, path string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	httpHandler(&messageFeed{}, func() int { return 0 }, false).ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	var body map[string]any
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, body
}

func trackDB(t *testing.T) {
	t.Helper()
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{HTTPServer: HTTPServerConfig{Address: "127.0.0.1:0", Tracks: true}}})
	openDB(t, "")
	if err := migrate(); err != nil {
		t.Fatal(err)
	}
}

// The MQTT 3.1.1 packet types the fake broker knows.
const (
	mqttConnect    = 1
	mqttPublish    = 3
	mqttSubscribe  = 8
	mqttPingReq    = 12
	mqttDisconnect = 14
)

const (
	madeUpAircraft = `{"response":{"aircraft":{"type":"Example 100","icao_type":"EX10","registration":"N00001","registered_owner":"Example Owner"}}}`
	madeUpRoute    = `{"response":{"flightroute":{"callsign":"DAL42","callsign_icao":"DAL42","callsign_iata":"DL42","airline":{"name":"Example Air"},"origin":{"icao_code":"KAAA","latitude":1.5},"destination":{"icao_code":"KBBB"}}}}`
)

var secretsOfTheMessage = []string{
	"JONES", "123456", "XY0042", "XY42", "N123AB", "555-123-4567", "A.B@EXAMPLE.COM", "ABC123", "abc123",
	"SECRETDECODE", "MADE-UP-STATION", "example.invalid", "35.5",
}

// usageDB is a database with the usage table, on disk when path is not empty.
func usageDB(t testing.TB, path string) {
	t.Helper()
	openDB(t, path)
	if err := db.AutoMigrate(&LLMUsage{}); err != nil {
		t.Fatal(err)
	}
}

type brokerConnect struct {
	username, password, willTopic, willMessage string
	willRetain                                 bool
}

// field takes a length-prefixed field off the front of body.
func field(body *[]byte) string {
	n := int(binary.BigEndian.Uint16(*body))
	f := string((*body)[2 : 2+n])
	*body = (*body)[2+n:]
	return f
}
