// Package testutil holds the test helpers that several packages use. No test may
// reach the internet: Main, which every package's TestMain calls, replaces the
// default HTTP transport with one that only lets loopback requests through, and
// lets no name be looked up, for the clients that dial by themselves.
// Only tests import it.
package testutil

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
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/newrelic/newrelic-telemetry-sdk-go/telemetry"
	log "github.com/sirupsen/logrus"
	"go.uber.org/goleak"
)

// Run `go test -update` to rewrite the golden files, then read the diff.
var update = flag.Bool("update", false, "rewrite golden files in testdata")

type GuardTransport struct{ Loopback http.RoundTripper }

func (g GuardTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Hostname()
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return g.Loopback.RoundTrip(r)
	}
	return nil, fmt.Errorf("tests must not reach the internet, tried %s", host)
}

// Main runs the tests of a package, and then what cleans up after all of them.
func Main(m *testing.M, cleanup ...func()) {
	http.DefaultTransport = GuardTransport{Loopback: http.DefaultTransport}
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("tests must not reach the internet")
	}}
	flag.Parse()
	if !testing.Verbose() {
		log.SetOutput(io.Discard)
	}
	// Fails the run if a test leaves a goroutine behind.
	// The decoder's regular expression timeouts run a clock, which ends by
	// itself some seconds after the last match.
	goleak.VerifyTestMain(m, goleak.IgnoreAnyFunction("github.com/dlclark/regexp2/v2.runClock"), goleak.Cleanup(func(code int) {
		for _, f := range cleanup {
			f()
		}
		os.Exit(code)
	}))
}

// UseConfig replaces the global config for one test.
func UseConfig(t testing.TB, c config.Config) {
	t.Helper()
	old := config.Active
	config.Active = c
	config.ApplyDefaults(&config.Active) // as a loaded config has them
	core.SetDialRules(config.Active.ACARSProcessorSettings)
	core.SetColorOutput(config.Active.ACARSProcessorSettings)
	t.Cleanup(func() {
		config.Active = old
		core.SetDialRules(old.ACARSProcessorSettings)
		core.SetColorOutput(old.ACARSProcessorSettings)
	})
}

// OpenDB points the global db at the SQLite database at path through
// InitSQLite, as the program does. An empty path means in-memory.
func OpenDB(t testing.TB, path string) {
	t.Helper()
	oldConfig, oldDB, oldPath := config.Active, core.DB, core.SqlitePath
	t.Cleanup(func() { config.Active, core.DB, core.SqlitePath = oldConfig, oldDB, oldPath })
	core.Settings.Database = core.ACARSProcessorDatabaseConfig{
		Enabled:            path != "",
		Type:               "sqlite",
		SQLiteDatabasePath: path,
	}
	if err := core.InitSQLite(); err != nil {
		t.Fatalf("InitSQLite(%q): %s", path, err)
	}
	sqlDB, err := core.DB.DB()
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

// NewTestDB gives the test an empty in-memory database with the schema.
func NewTestDB(t testing.TB) {
	t.Helper()
	OpenDB(t, "")
	if err := core.DB.AutoMigrate(core.ACARSMessage{}, core.VDLM2Message{}); err != nil {
		t.Fatal(err)
	}
}

type FakeRequest struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Body   string
}

// FakeServer records every request it receives. It replies 200 and "{}"
// unless respond is set.
type FakeServer struct {
	*httptest.Server
	Respond  http.HandlerFunc
	Requests chan FakeRequest

	mu   sync.Mutex
	seen []FakeRequest
}

func NewFakeServer(t testing.TB) *FakeServer {
	t.Helper()
	f := newFakeServer(httptest.NewServer)
	t.Cleanup(f.Close)
	return f
}

func newFakeServer(start func(http.Handler) *httptest.Server) *FakeServer {
	f := &FakeServer{Requests: make(chan FakeRequest, 100)}
	f.Server = start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		req := FakeRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Header: r.Header.Clone(), Body: string(body)}
		f.mu.Lock()
		f.seen = append(f.seen, req)
		f.mu.Unlock()
		select {
		case f.Requests <- req:
		default:
		}
		if f.Respond != nil {
			f.Respond(w, r)
			return
		}
		_, _ = io.WriteString(w, "{}")
	}))
	return f
}

func (f *FakeServer) All() []FakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]FakeRequest(nil), f.seen...)
}

func DecodeACARS(t testing.TB, data string) (m core.ACARSMessage) {
	t.Helper()
	if err := json.Unmarshal([]byte(data), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func DecodeVDLM2(t testing.TB, data string) (m core.VDLM2Message) {
	t.Helper()
	if err := json.Unmarshal([]byte(data), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func ReadFile(t testing.TB, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Samples returns the input files in testdata/<kind>, without golden files.
func Samples(t testing.TB, kind string) (paths []string) {
	t.Helper()
	all, err := filepath.Glob(Repo(filepath.Join("testdata", kind, "*.json")))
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

// CompareGolden compares got, as indented JSON, with the golden file.
func CompareGolden(t testing.TB, golden string, got any) {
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
	want := strings.ReplaceAll(ReadFile(t, golden), "\r\n", "\n")
	if string(b) != want {
		t.Errorf("%s differs, got:\n%s", golden, b)
	}
}

// WriteLines is a file holding the lines, for a replay.
func WriteLines(t testing.TB, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "saved.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// CompiledPattern compiles a regex as loading the config does.
func CompiledPattern(t *testing.T, pattern string) {
	t.Helper()
	if core.CompiledRegexes[pattern] == nil {
		core.CompiledRegexes[pattern] = regexp.MustCompile(pattern)
		t.Cleanup(func() { delete(core.CompiledRegexes, pattern) })
	}
}

// Answers is a fake ADS-B service that answers every request the same way.
func Answers(t *testing.T, status int, body string) *FakeServer {
	t.Helper()
	f := NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
	return f
}

func ADSBdbServer(t *testing.T) *FakeServer {
	t.Helper()
	f := NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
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

func FlightMessage(tail, flight string) core.APMessage {
	m := ReceivedMessage()
	m[core.ACARSProcessorPrefix+"TailCode"] = tail
	m[core.ACARSProcessorPrefix+"FlightNumber"] = flight
	return m
}

// Annotation is a full reply, with the given summary.
func Annotation(summary string) string {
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

func MakeLLMAnnotator(url string) annotators.LLMAnnotator {
	return annotators.LLMAnnotator{LLMEndpoint: core.LLMEndpoint{URL: url + "/v1", Model: "made-up", UserPrompt: "Explain it."}}
}

// Annotate runs an annotator against a service that knows the aircraft and
// returns only what the annotator added.
func Annotate(t *testing.T, a core.Annotator, body string) core.APMessage {
	t.Helper()
	f := ServeJSON(t, body)
	PointADSBAt(t, f)
	if tar1090, ok := a.(annotators.Tar1090Annotator); ok {
		tar1090.URL = f.URL
		a = tar1090
	}
	m, err := a.Annotate(core.NewStore(), ReceivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	for key := range ReceivedMessage() {
		delete(m, key)
	}
	return m
}

// PointADSBAt sends ADS-B Exchange lookups to a fake server.
func PointADSBAt(t *testing.T, f *FakeServer) {
	t.Helper()
	old := annotators.Adsbapiv2
	annotators.Adsbapiv2 = f.URL + "/v2/%s"
	t.Cleanup(func() { annotators.Adsbapiv2 = old })
}

// ServeJSON is a fake server that answers every request with body.
func ServeJSON(t *testing.T, body string) *FakeServer {
	t.Helper()
	f := NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }
	return f
}

// LoadTestConfig runs LoadConfig on one file, starting from an empty config.
func LoadTestConfig(t *testing.T, path string) config.Config {
	t.Helper()
	UseConfig(t, config.Config{})
	oldPath, oldRegexes := core.ConfigFilePath, core.CompiledRegexes
	t.Cleanup(func() { core.ConfigFilePath, core.CompiledRegexes = oldPath, oldRegexes })
	core.ConfigFilePath, core.CompiledRegexes = path, core.PrecompiledRegex{}
	if _, err := config.LoadConfig(); err != nil {
		t.Fatal(err)
	}
	return config.Active
}

// CopyFixtureDB copies testdata/v2.0.3.db, a database written by the upstream
// v2.0.3 program (CGO SQLite) from made-up messages. It holds 5 ACARS and 3
// VDLM2 rows; 2 ACARS and 1 VDLM2 rows were never processed.
func CopyFixtureDB(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(Repo("testdata/v2.0.3.db"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "messages.db")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

type RoundTripFunc func(*http.Request) (*http.Response, error)

func (f RoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Containing reports whether one of the messages contains part.
func Containing(messages []string, part string) bool {
	return slices.ContainsFunc(messages, func(m string) bool { return strings.Contains(m, part) })
}

// WriteConfig writes a config file and returns its path.
func WriteConfig(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func DelayedWebhook(url, delay string) receivers.ReceiverStep {
	return receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: url, Method: "POST",
		PublicationDelay:  core.PublicationDelay{Delay: delay},
		PayloadGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}`}}
}

// Message builds a made-up message. Empty values are left out, as they would be
// by a SelectedFields list.
func Message(icao, tail, label, number, text string) core.APMessage {
	m := core.APMessage{}
	for key, value := range map[string]string{
		"ICAO": icao, "TailCode": tail, "Label": label, "MessageNumber": number, "MessageText": text,
	} {
		if value != "" {
			m[core.ACARSProcessorPrefix+key] = value
		}
	}
	return m
}

// At is a made-up message with a decoded position.
func At(tail string, latitude, longitude float64) core.APMessage {
	m := Message("", tail, "H1", "", "MADE UP")
	core.AddPosition(m, core.NewPosition(latitude, longitude, "test"))
	return m
}

func Geofence(mode string, zones ...filters.GeofenceZone) filters.GeofenceFilter {
	return filters.GeofenceFilter{Mode: mode, Zones: zones, Memory: filters.NewZoneMemory()}
}

// Made-up places: a circle of 10 NM and a square around 40,-75.
var (
	TestCircle = filters.GeofenceZone{Name: "field", Center: "40,-75", RadiusNm: 10}
	TestSquare = filters.GeofenceZone{Name: "box", Polygon: []string{"41,-76", "41,-74", "39,-74", "39,-76"}}
	// Crosses the antimeridian.
	TestPacific = filters.GeofenceZone{Name: "pacific", Polygon: []string{"1,179", "1,-179", "-1,-179", "-1,179"}}
)

type FilterCase struct {
	Filter filters.BuiltinFilter
	M      core.APMessage
	Want   bool // true when the message is filtered out
}

func CheckFilters(t *testing.T, cases map[string]FilterCase) {
	t.Helper()
	for name, test := range cases {
		got, reason, err := test.Filter.Filter(nil, test.M)
		if err != nil {
			t.Errorf("%s: %s", name, err)
		}
		if got != test.Want {
			t.Errorf("%s: filtered = %t (%s), want %t", name, got, reason, test.Want)
		}
	}
}

func RestoreLogLevel(t *testing.T) {
	level := log.GetLevel()
	t.Cleanup(func() { log.SetLevel(level) })
}

// Logs is what was logged. A test may read it while the program still logs.
type Logs struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *Logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *Logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

func (l *Logs) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.text.Reset()
}

func CaptureLogs(t *testing.T) *Logs {
	t.Helper()
	logs := &Logs{}
	out, level := log.StandardLogger().Out, log.GetLevel()
	log.SetOutput(logs)
	log.SetLevel(log.DebugLevel)
	t.Cleanup(func() { log.SetOutput(out); log.SetLevel(level) })
	return logs
}

// UseNewRelicAt sends New Relic events to a fake server.
func UseNewRelicAt(t *testing.T, url string) {
	t.Helper()
	old := receivers.NewRelicOptions
	receivers.NewRelicOptions = []func(*telemetry.Config){telemetry.ConfigEventsURLOverride(url + "/events")}
	t.Cleanup(func() { receivers.NewRelicOptions = old })
}

// UseShutdownContext replaces the shutdown context for one test and returns
// the function that "stops the program".
func UseShutdownContext(t *testing.T) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	restore := core.SetShutdown(ctx)
	t.Cleanup(func() { restore(); cancel() })
	return cancel
}

func LoadWarnings(t *testing.T, contents string) (config.Config, []string) {
	t.Helper()
	UseConfig(t, config.Config{})
	oldPath, oldRegexes := core.ConfigFilePath, core.CompiledRegexes
	t.Cleanup(func() { core.ConfigFilePath, core.CompiledRegexes = oldPath, oldRegexes })
	core.ConfigFilePath, core.CompiledRegexes = WriteConfig(t, contents), core.PrecompiledRegex{}
	warnings, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	return config.Active, warnings
}

func ChatReply(content, finish string, tokens int) string {
	b, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"finish_reason": finish, "message": map[string]any{"role": "assistant", "content": content}}},
		"usage":   map[string]any{"total_tokens": tokens},
	})
	if err != nil {
		panic(err)
	}
	return string(b)
}

// FakeModel answers chat requests with content, as the OpenAI API does.
func FakeModel(t testing.TB, content string) *FakeServer {
	t.Helper()
	f := NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, ChatReply(content, "stop", 100))
	}
	return f
}

// LLMEnv is a config, a usage table and the modules' state for one test.
func LLMEnv(t testing.TB, settings core.LLMSettings) *core.Store {
	t.Helper()
	UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{LLM: settings}})
	UsageDB(t, "")
	s := core.NewStore()
	t.Cleanup(s.Close)
	return s
}

func LLMFilter(url string) filters.LLMFilter {
	return filters.LLMFilter{LLMEndpoint: core.LLMEndpoint{URL: url + "/v1", Model: "made-up", UserPrompt: "Is it about coffee?"}}
}

const (
	Yes = `{"interesting": true, "score": 80, "category": "crew", "reason": "a person wrote it"}`
	No  = `{"interesting": false, "score": 5, "category": "routine", "reason": "automatic report"}`
)

func SentChat(t testing.TB, r FakeRequest) (c chatRequest) {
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

func AssertHidden(t *testing.T, text, sent string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(strings.ToUpper(sent), strings.ToUpper(secret)) {
			t.Errorf("%q: %q was sent: %q", text, secret, sent)
		}
	}
}

// SentText is the text a public webhook is sent for m after redaction.
func SentText(t *testing.T, m *core.ACARSMessage, redact receivers.RedactStep, before ...config.ProcessingStep) string {
	t.Helper()
	network := NewFakeServer(t)
	steps := append(before, config.ProcessingStep{Redact: redact, Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{
		PublicPosting: core.PublicPosting{Public: true}, URL: network.URL, Method: "POST",
		PayloadGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}`,
	}}})
	var paced []string
	for _, step := range before {
		paced = append(paced, step.Annotate.Airframes.URL, step.Annotate.ADSBdb.URL)
	}
	s := UnpacedStore(paced...)
	defer s.Close()
	app.NewPipeline(steps, s).Process(core.APMessageQeueueItem{Message: m, APMessage: m.Prepare()})
	return OnlyRequest(t, network).Body
}

// FakePlanespotters answers photo lookups and records the paths asked for.
func FakePlanespotters(t *testing.T, status int, body string) *[]string {
	t.Helper()
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	asked := &[]string{}
	var mu sync.Mutex // several lookups may ask at once
	http.DefaultTransport = RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != "api.planespotters.net" {
			return old.RoundTrip(r)
		}
		mu.Lock()
		*asked = append(*asked, r.URL.EscapedPath())
		mu.Unlock()
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	return asked
}

const OnePhoto = `{"photos":[{"thumbnail_large":{"src":"https://example.invalid/thumb.jpg"},"link":"https://example.invalid/photo","photographer":"Made Up Person"}]}`

func DecodeDiscord(t *testing.T, body string) (m receivers.DiscordWebhookMessage) {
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

func TextMessage(text string) core.APMessage {
	return core.APMessage{core.ACARSProcessorPrefix + "MessageText": text}
}

func NewFakeBroker(t *testing.T) *fakeBroker {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &fakeBroker{
		Address:    "mqtt://" + listener.Addr().String(),
		Connects:   make(chan BrokerConnect, 10),
		Ended:      make(chan struct{}, 10),
		Published:  make(chan brokerPublish, 100),
		Released:   make(chan struct{}, 10),
		Subscribed: make(chan string, 10),
		done:       make(chan struct{}),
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
		close(b.done)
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
	Address    string
	Connects   chan BrokerConnect
	Ended      chan struct{} // one for each connection that has ended, from either side
	Published  chan brokerPublish
	Released   chan struct{} // one for each publication at QoS 2 that is complete
	Subscribed chan string
	Silent     atomic.Bool // while set, no publication is acknowledged
	lock       sync.Mutex  // the writes and conns
	conns      []net.Conn
	done       chan struct{} // closed at the end of the test
}

func (b *fakeBroker) write(conn net.Conn, p ...byte) {
	b.lock.Lock()
	defer b.lock.Unlock()
	_, _ = conn.Write(p)
}

// give passes v on to the test, which may have ended without reading it.
func give[T any](b *fakeBroker, to chan<- T, v T) {
	select {
	case to <- v:
	case <-b.done:
	}
}

// Latest is the connection made last.
func (b *fakeBroker) Latest() net.Conn {
	b.lock.Lock()
	defer b.lock.Unlock()
	return b.conns[len(b.conns)-1]
}

func (b *fakeBroker) serve(conn net.Conn) {
	defer func() {
		_ = conn.Close()
		select {
		case b.Ended <- struct{}{}:
		default:
		}
	}()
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
			c := BrokerConnect{WillRetain: flags&0x20 != 0}
			if flags&0x04 != 0 {
				c.WillTopic, c.WillMessage = field(&body), field(&body)
			}
			if flags&0x80 != 0 {
				c.Username = field(&body)
			}
			if flags&0x40 != 0 {
				c.Password = field(&body)
			}
			give(b, b.Connects, c)
			b.write(conn, 0x20, 2, 0, 0)
		case mqttPublish:
			p := brokerPublish{QoS: header >> 1 & 3, Retain: header&1 != 0, Topic: field(&body)}
			if p.QoS > 0 {
				id := body[:2]
				body = body[2:]
				if !b.Silent.Load() {
					// Acknowledged, or at QoS 2 received.
					b.write(conn, 0x30+p.QoS<<4, 2, id[0], id[1])
				}
			}
			p.Payload = body
			give(b, b.Published, p)
		case mqttRelease:
			b.write(conn, 0x70, 2, body[0], body[1])
			give(b, b.Released, struct{}{})
		case mqttSubscribe:
			id := body[:2]
			body = body[2:]
			topic := field(&body)
			b.write(conn, 0x90, 3, id[0], id[1], 0)
			give(b, b.Subscribed, topic)
		case mqttPingReq:
			b.write(conn, 0xd0, 0)
		case mqttDisconnect:
			return
		}
	}
}

// Say publishes to the client, at QoS 0 and in under 128 bytes.
func (b *fakeBroker) Say(topic, payload string) {
	p := []byte{0x30, byte(2 + len(topic) + len(payload)), 0, byte(len(topic))}
	b.write(b.Latest(), append(append(p, topic...), payload...)...)
}

// Soon is the next value from c, which is what the test waits for. The limit is
// only there to name it if it never comes.
func Soon[T any](t *testing.T, c <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(30 * time.Second):
		t.Fatalf("%s did not come", what)
		panic("not reached")
	}
}

// Within is Soon for something that must not take longer than limit.
func Within[T any](t *testing.T, c <-chan T, limit time.Duration, what string) T {
	t.Helper()
	start := time.Now()
	v := Soon(t, c, what)
	if took := time.Since(start); took > limit {
		t.Errorf("%s took %s, over %s", what, took, limit)
	}
	return v
}

// Next is the next publication, which must be on topic.
func (b *fakeBroker) Next(t *testing.T, topic string) brokerPublish {
	t.Helper()
	p := Soon(t, b.Published, "a publication to "+topic)
	if p.Topic != topic {
		t.Fatalf("published to %s, want %s", p.Topic, topic)
	}
	return p
}

type brokerPublish struct {
	Topic   string
	Payload []byte
	QoS     byte
	Retain  bool
}

// DiscordPayloadOf sends message and returns what Discord was given.
func DiscordPayloadOf(t *testing.T, d receivers.DiscordReceiver, message core.APMessage) receivers.DiscordWebhookMessage {
	t.Helper()
	f := NewFakeServer(t)
	d.URL = f.URL
	if err := Send(d, core.NewStore(), message); err != nil {
		t.Fatal(err)
	}
	r := OnlyRequest(t, f)
	if r.Method != http.MethodPost {
		t.Errorf("method = %s", r.Method)
	}
	if got := r.Header.Get("Content-Type"); got != "application/json" && !strings.HasPrefix(got, "multipart/form-data;") {
		t.Errorf("Content-Type = %q", got)
	}
	if got := r.Header.Get("User-Agent"); got != core.WebhookUserAgent {
		t.Errorf("User-Agent = %q", got)
	}
	return DecodeDiscord(t, r.Body)
}

// DownURL is a loopback URL with nothing listening on it. Its port is that of the
// calling end of a connection which stays open until the test ends: a connection
// to it is refused, and no server of a test can be given the port meanwhile.
func DownURL(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	// With an address of its own to call from, the port is taken for good.
	from := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}}
	c, err := from.DialContext(t.Context(), "tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return "http://" + c.LocalAddr().String()
}

func OnlyRequest(t *testing.T, f *FakeServer) FakeRequest {
	t.Helper()
	got := f.All()
	if len(got) != 1 {
		t.Fatalf("%d requests, want 1", len(got))
	}
	return got[0]
}

// ReceivedMessage is what every receiver test sends.
func ReceivedMessage() core.APMessage {
	return core.APMessage{
		core.ACARSProcessorPrefix + "TailCode":      "N00001",
		core.ACARSProcessorPrefix + "MessageText":   "MADE UP MESSAGE",
		core.ACARSProcessorPrefix + "FlightNumber":  "XX0001",
		core.ACARSProcessorPrefix + "ThumbnailLink": "https://example.invalid/thumb.jpg",
	}
}

// Send sends m to one receiver, without the step around it.
func Send(r core.Receiver, s *core.Store, m core.APMessage) error {
	_, err := r.Send(s, core.Delivery{Message: m})
	return err
}

func AssertNoSecrets(t *testing.T, what, sent string) {
	t.Helper()
	upper := strings.ToUpper(sent)
	for _, secret := range secretsOfTheMessage {
		if strings.Contains(upper, strings.ToUpper(secret)) {
			t.Errorf("%s has %q: %s", what, secret, sent)
		}
	}
}

// A message with something of each kind that must not get out.
func SensitiveMessage() core.APMessage {
	m := core.ACARSMessage{
		AircraftTailCode: ".N123AB", FlightNumber: "XY0042", ICAO: "ABC123", Label: "5Z", Timestamp: 1_700_000_000,
		FrequencyMHz: 131.55, StationID: "MADE-UP-STATION", MessageNumber: "M01A",
		MessageText: "CAPT JONES EMP 123456 ON XY42 N123AB CALL 555-123-4567 OR A.B@EXAMPLE.COM",
		Libacars:    `{"arinc622":{"secret":"SECRETDECODE"}}`,
	}.Prepare()
	m["Tar1090Annotator.Registration"] = "N123AB"
	m["Tar1090Annotator.Tar1090Link"] = "http://example.invalid/?icao=abc123"
	m[core.ACARSProcessorPrefix+"AircraftLatitude"] = 35.5
	m[core.ACARSProcessorPrefix+"ThumbnailLink"] = "https://example.invalid/N123AB.jpg"
	return m
}

// NoRetryWait makes retries immediate for one test.
func NoRetryWait(t *testing.T) {
	t.Helper()
	old := core.RetryDelays
	core.RetryDelays = [len(old)]time.Duration{}
	t.Cleanup(func() { core.RetryDelays = old })
}

// Pending tells whether a send failed in a way worth trying again later.
func Pending(err error) bool {
	var p *core.PendingError
	return errors.As(err, &p)
}

// ResetStats starts the counters over for one test.
func ResetStats(t testing.TB) {
	t.Helper()
	reset := app.ResetRunCounters
	reset()
	t.Cleanup(reset)
}

// UnpacedStore is a store that keeps the pace of the services at these addresses
// on a clock of its own: a request that waits for its turn moves that clock, and
// takes no time. A service without an address of its own ("") is passed over.
func UnpacedStore(services ...string) *core.Store {
	s := core.NewStore()
	for _, service := range services {
		if service == "" {
			continue
		}
		var slept atomic.Int64
		l, start := core.LimiterFor(s, service), time.Now()
		l.Now = func() time.Time { return start.Add(time.Duration(slept.Load())) }
		l.Sleep = func(d time.Duration) { slept.Add(int64(d)) }
	}
	return s
}

// Fix is a made-up message with a position, received seconds after a start.
func Fix(tail string, seconds int, latitude, longitude float64) core.APMessage {
	m := At(tail, latitude, longitude)
	m[core.ACARSProcessorPrefix+"UnixTimestampMs"] = time.Date(2026, 1, 1, 0, 0, seconds, 0, time.UTC).UnixMilli()
	return m
}

func GetTrack(t *testing.T, path string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	dir := t.TempDir()
	host := app.NewHost(app.HostOptions{ConfigDir: dir})
	t.Cleanup(host.Close)
	host.Attach(&app.Runner{Tracks: core.Settings.HTTPServer.Tracks, DB: core.DB})
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.AddCookie(SignIn(t, host, dir))
	host.Handler().ServeHTTP(w, r)
	var body map[string]any
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, body
}

// SignIn sets a password on the Host, whose login files are in dir, and returns the cookie of the session that does it, for a
// test of a route that needs a session. The Host used by a request must be
// "example.com", the one httptest gives, which setup then allows.
func SignIn(t *testing.T, host *app.Host, dir string) *http.Cookie {
	t.Helper()
	host.Auth() // makes the setup code
	handler := host.Handler()
	code, err := os.ReadFile(filepath.Join(dir, "setup-code.txt"))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"code": strings.TrimSpace(string(code)), "password": "made-up password for tests"})
	r := httptest.NewRequest(http.MethodPost, "/api/setup", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent || len(w.Result().Cookies()) == 0 {
		t.Fatalf("setup: %d %s", w.Code, w.Body)
	}
	return w.Result().Cookies()[0]
}

func TrackDB(t *testing.T) {
	t.Helper()
	UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{HTTPServer: core.HTTPServerConfig{Address: "127.0.0.1:0", Tracks: true}}}) //nolint:staticcheck // tests start the server on a free port through the legacy key
	OpenDB(t, "")
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
}

// The MQTT 3.1.1 packet types the fake broker knows.
const (
	mqttConnect    = 1
	mqttPublish    = 3
	mqttRelease    = 6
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

// UsageDB is a database with the usage table, on disk when path is not empty.
func UsageDB(t testing.TB, path string) {
	t.Helper()
	OpenDB(t, path)
	if err := core.DB.AutoMigrate(&core.LLMUsage{}); err != nil {
		t.Fatal(err)
	}
}

type BrokerConnect struct {
	Username, Password, WillTopic, WillMessage string
	WillRetain                                 bool
}

// field takes a length-prefixed field off the front of body.
func field(body *[]byte) string {
	n := int(binary.BigEndian.Uint16(*body))
	f := string((*body)[2 : 2+n])
	*body = (*body)[2+n:]
	return f
}

// Repo is the path of a file of the source tree, given from its root.
func Repo(path string) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", filepath.FromSlash(path))
}
