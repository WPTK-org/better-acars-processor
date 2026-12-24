package app_test

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	log "github.com/sirupsen/logrus"
	"go.uber.org/goleak"
)

// newHost is a Host that is closed at the end of the test. One that is not stays
// on the process's list, and each later change of a source starts a goroutine of it.
func newHost(t *testing.T, options app.HostOptions) *app.Host {
	t.Helper()
	host := app.NewHost(options)
	t.Cleanup(host.Close)
	return host
}

// servedHost starts a Host's web server on a port the system gives, and closes
// it at the end of the test.
func servedHost(t *testing.T, interactive bool) *app.Host {
	t.Helper()
	host := newHost(t, app.HostOptions{Listen: "127.0.0.1:0", Interactive: interactive, ConfigDir: t.TempDir()})
	if err := host.Serve(); err != nil {
		t.Fatal(err)
	}
	return host
}

func healthz(host *app.Host) (code int, body string, err error) {
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Get("http://" + host.Addr() + "/healthz")
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	text, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(text), nil
}

// signedGet is a GET to the served Host from a signed-in client.
func signedGet(t *testing.T, host *app.Host, path string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://"+host.Addr()+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(host.TestSessionAt(host.Addr()))
	return req
}

// useProgramGlobals saves what Host.Start replaces and puts it back.
func useProgramGlobals(t *testing.T) {
	t.Helper()
	testutil.UseConfig(t, config.Config{})
	testutil.OpenDB(t, "")
	testutil.UseShutdownContext(t)
	testutil.ResetStats(t)
	t.Cleanup(func() { config.Commit(config.Loaded{}) })
}

func webhookConfig(url string, steps int) []byte {
	var b strings.Builder
	b.WriteString("ACARSProcessorSettings: {LogLevel: warn}\nSteps:\n")
	for range steps {
		b.WriteString("  - Send: {Webhook: {URL: " + url + ", Method: POST, PayloadGoTemplate: x}}\n")
	}
	return []byte(b.String())
}

// A new config is applied by stopping the run and starting another in the same
// process, and the web server answers all the while.
func TestRunRestartsInProcess(t *testing.T) {
	useProgramGlobals(t)
	f := testutil.NewFakeServer(t)
	host := servedHost(t, false)
	if state, _ := host.State(); state != app.RunStopped {
		t.Fatalf("before a start: %s", state)
	}
	var failures atomic.Int32
	var polled sync.WaitGroup
	stopPolling := make(chan struct{})
	polled.Go(func() {
		for {
			select {
			case <-stopPolling:
				return
			default:
			}
			if _, _, err := healthz(host); err != nil {
				t.Error("the server stopped answering:", err)
				failures.Add(1)
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	})
	defer func() { close(stopPolling); polled.Wait() }()

	var contexts []context.Context
	for steps := 1; steps <= 2; steps++ {
		if err := host.Start(context.Background(), webhookConfig(f.URL, steps), t.TempDir(), "test config"); err != nil {
			t.Fatal(err)
		}
		if state, _ := host.State(); state != app.RunRunning || len(config.Active.Steps) != steps {
			t.Errorf("run %d: state %s with %d steps", steps, state, len(config.Active.Steps))
		}
		if code, _, err := healthz(host); err != nil || code != http.StatusOK {
			t.Errorf("run %d: /healthz %d %v", steps, code, err)
		}
		// What the run before counted is not this run's.
		if n := app.Received.Total() + app.Finished.Load() + core.SentTo.Total(); n != 0 {
			t.Errorf("run %d starts with %d counted by the run before", steps, n)
		}
		sendOne(t, host, f)
		contexts = append(contexts, core.Shutdown())
		host.Stop()
		if app.Received.Total() == 0 || app.Finished.Load() == 0 || core.SentTo.Total() == 0 {
			t.Errorf("run %d counted nothing: received %d, finished %d, sent %d", steps, app.Received.Total(), app.Finished.Load(), core.SentTo.Total())
		}
		if state, _ := host.State(); state != app.RunStopped {
			t.Errorf("after a stop: %s", state)
		}
		if code, _, err := healthz(host); err != nil || code != http.StatusOK {
			t.Errorf("after stop %d: /healthz %d %v", steps, code, err)
		}
	}
	if contexts[0] == contexts[1] || contexts[0].Err() == nil || contexts[1].Err() == nil {
		t.Error("each run needs its own shutdown context, which its stop ends")
	}
	if failures.Load() != 0 {
		t.Error("the server did not answer through a restart")
	}
}

// Stop, Start, Stop with the modules that run their own goroutines leaves none
// behind: a watchlist refresh, a forward connection, an MQTT client and a
// webhook. Each run is waited for until every one of them has done its work,
// so that a Stop cannot be ahead of them by luck.
func TestRunRestartLeaksNothing(t *testing.T) {
	useProgramGlobals(t)
	webhook := testutil.NewFakeServer(t)
	list := testutil.NewFakeServer(t)
	list.Respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "$ICAO,$Registration,$Operator,$Type,$ICAO Type,#CMPG,$Tag 1,$#Tag 2,$#Tag 3,Category,$#Link\nABC123,G-ABCD,Made Up Air,Made Up 1,MU1,Mil,Tag One,,,Other,\n")
	}
	broker := testutil.NewFakeBroker(t)
	forward := newTCPSink(t)
	dir := t.TempDir()
	cache := filepath.Join(dir, "list.csv")
	config := `
ACARSProcessorSettings: {LogLevel: warn}
Steps:
  - Annotate:
      Watchlist: {URL: ` + list.URL + `, CacheFile: ` + filepath.ToSlash(cache) + `, RefreshHours: 1}
    Send:
      Webhook: {URL: ` + webhook.URL + `, Method: POST, PayloadGoTemplate: x}
      MQTT: {Broker: ` + broker.Address + `, TopicPrefix: leak}
      Forward: {Address: ` + forward.Address + `, Protocol: tcp}
`
	// Taken before anything of the Host starts, so that only what was there
	// already is ignored.
	before := goleak.IgnoreCurrent()
	host := servedHost(t, false)
	for run := 1; run <= 2; run++ {
		// The second run must write its own copy.
		for _, old := range cached(dir) {
			if err := os.Remove(old); err != nil {
				t.Fatal(err)
			}
		}
		if err := host.Start(context.Background(), []byte(config), dir, "leak config"); err != nil {
			t.Fatal(err)
		}
		sendOne(t, host, webhook)
		waitFor(t, "the watchlist cache file", func() bool { return len(cached(dir)) > 0 })
		select {
		case line := <-forward.Lines:
			if !strings.Contains(line, "MADE UP") {
				t.Errorf("run %d: forwarded %q", run, line)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("run %d: nothing was forwarded", run)
		}
		for published := false; !published; {
			select {
			case p := <-broker.Published:
				published = p.Topic == "leak/message"
			case <-time.After(10 * time.Second):
				t.Fatalf("run %d: nothing was published to the broker", run)
			}
		}
		host.Stop()
	}
	host.Close()
	forward.Close()
	// The shared client keeps idle connections for the next request, which is
	// not a leak; the servers end them.
	webhook.CloseClientConnections()
	list.CloseClientConnections()
	if err := goleak.Find(before, goleak.IgnoreAnyFunction("github.com/dlclark/regexp2/v2.runClock")); err != nil {
		t.Errorf("goroutines left after Start, Stop, Start, Stop: %v", err)
	}
}

// A failing config keeps the server up with the reason, and a run can start
// once the config is right.
func TestBadConfigKeepsServer(t *testing.T) {
	useProgramGlobals(t)
	host := servedHost(t, false)
	err := host.Start(context.Background(), []byte("Stepz: []\nSteps:\n  - Filter: {Builtin: {RequireAllRegexMatches: ['(']}}\n"), t.TempDir(), "bad.yaml")
	if err == nil || app.ExitCode(err) != config.ExitConfig {
		t.Fatalf("start: %v, exit %d", err, app.ExitCode(err))
	}
	state, lines := host.State()
	if state != app.RunFailed || len(lines) == 0 || !strings.HasPrefix(lines[0], "error: ") {
		t.Errorf("state %s %q", state, lines)
	}
	// What loaded of a config that failed is committed, for the log settings
	// and the lines of the failed page; no run starts on it.
	if len(config.Active.Steps) != 1 || host.Run() != nil {
		t.Errorf("%d steps committed of a config that failed, run %v", len(config.Active.Steps), host.Run())
	}
	if code, body, err := healthz(host); err != nil || code != http.StatusServiceUnavailable || strings.TrimSpace(body) != "not running" {
		t.Errorf("/healthz: %d %q %v", code, body, err)
	}
	if resp, err := http.DefaultClient.Do(signedGet(t, host, "/healthz")); err != nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("/healthz with a session: %v", err)
	} else {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !strings.Contains(string(body), "error: ") {
			t.Errorf("/healthz with a session: %q", body)
		}
	}
	for _, path := range []string{"/api/messages", "/metrics"} {
		resp, err := http.DefaultClient.Do(signedGet(t, host, path))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Errorf("%s: %v", path, err)
		}
		if resp != nil {
			_ = resp.Body.Close()
		}
	}
	if err := host.Start(context.Background(), []byte("Steps: []\n"), t.TempDir(), "good.yaml"); err != nil {
		t.Fatal(err)
	}
	host.Stop()
	if code, _, _ := healthz(host); code != http.StatusOK {
		t.Errorf("after a good config: %d", code)
	}
}

// No config file is an empty config, which starts.
func TestNoConfigFileStarts(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "config.yaml")
	data, notices, err := config.ReadFile(missing, true)
	if err != nil || len(data) != 0 || len(notices) != 1 || !strings.Contains(notices[0], "empty config") {
		t.Fatalf("%q %q %v", data, notices, err)
	}
	useProgramGlobals(t)
	host := servedHost(t, false)
	if err := host.Start(context.Background(), data, filepath.Dir(missing), missing, notices...); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	if state, _ := host.State(); state != app.RunRunning {
		t.Errorf("state %s", state)
	}
	if code, _, err := healthz(host); err != nil || code != http.StatusOK {
		t.Errorf("/healthz %d %v", code, err)
	}
}

// endOfInputHook calls fn when the stdin reader logs that its input ended.
type endOfInputHook struct{ fn func() }

func (*endOfInputHook) Levels() []log.Level { return []log.Level{log.InfoLevel} }
func (h *endOfInputHook) Fire(e *log.Entry) error {
	if strings.Contains(e.Message, "end of standard input") {
		h.fn()
	}
	return nil
}

// Standard input cannot be stopped, so a second start would read it twice.
func TestStdinRefusesRestart(t *testing.T) {
	useProgramGlobals(t)
	// Made before the reader's cleanup is registered: its own cleanup puts the
	// globals back, and must run after the reader has ended, not before.
	broken := brokenDBConfig(t, t.TempDir())
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldStdin := os.Stdin
	os.Stdin = r
	// The stdin reader outlives the Runner and logs when its input ends, which
	// reads core.Settings. Wait for that line before the globals are restored.
	ended := make(chan struct{})
	var once sync.Once
	oldLevel := log.GetLevel()
	log.SetLevel(log.InfoLevel)
	hook := &endOfInputHook{func() { once.Do(func() { close(ended) }) }}
	log.AddHook(hook)
	t.Cleanup(func() {
		_ = w.Close()
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Error("the stdin reader did not end")
		}
		_ = r.Close()
		os.Stdin = oldStdin
		log.SetLevel(oldLevel)
	})
	host := servedHost(t, true)
	// A first start that fails before there is a reader leaves nothing to
	// double, so the next one is allowed.
	if err := host.Start(context.Background(), broken, t.TempDir(), "broken.yaml"); err == nil {
		t.Fatal("the broken config started")
	}
	if err := host.Start(context.Background(), []byte("Steps: []\n"), t.TempDir(), "stdin.yaml"); err != nil {
		t.Fatal(err)
	}
	host.Stop()
	if err := host.Start(context.Background(), []byte("Steps: []\n"), t.TempDir(), "stdin.yaml"); !errors.Is(err, app.ErrStdinRestart) {
		t.Errorf("a second start: %v", err)
	}
	if code, _, err := healthz(host); err != nil || code != http.StatusOK {
		t.Errorf("/healthz %d %v", code, err)
	}
}

// sendOne puts a made-up message into the run and waits for the webhook step to
// send it, so that every module has been used.
func sendOne(t *testing.T, host *app.Host, webhook *testutil.FakeServer) {
	t.Helper()
	q := host.Run().Queue
	app.Ingest("test", "", []byte(strings.TrimSpace(line(madeUpACARS, "MADE UP"))), q, q.Add)
	select {
	case <-webhook.Requests:
	case <-time.After(10 * time.Second):
		t.Fatal("nothing was sent")
	}
}

func TestListenPrecedence(t *testing.T) {
	for _, c := range []struct {
		flag, env, file, want string
		bad                   bool
	}{
		{"", "", "", app.DefaultListen, false},
		{"", "", "127.0.0.1:8080", "127.0.0.1:8080", false},
		{"", "0.0.0.0:9000", "127.0.0.1:8080", "0.0.0.0:9000", false},
		{"127.0.0.1:1", "0.0.0.0:9000", "127.0.0.1:8080", "127.0.0.1:1", false},
		{"", "", ":15580", ":15580", false},
		{"OFF", "127.0.0.1:1", "", app.ListenOff, false},
		{"", "off", "127.0.0.1:8080", app.ListenOff, false},
		{"nonsense", "", "", "", true},
		{"127.0.0.1:99999", "", "", "", true},
	} {
		got, err := app.ResolveListen(c.flag, c.env, c.file)
		if got != c.want || (err != nil) != c.bad {
			t.Errorf("%+v: %q, %v", c, got, err)
		}
	}
}

// The profiler's port comes from the flag, the variable or the file, in that
// order, is bound once at start, and is not read again when a run restarts.
func TestProfilePortStartOnly(t *testing.T) {
	for _, c := range []struct {
		flag, env  string
		file, want int
		bad        bool
		asked      bool
	}{
		{"", "", 0, 0, false, false},
		{"", "", 7000, 7000, false, false},
		{"", " ", 7000, 7000, false, false},
		{"", "7001", 7000, 7001, false, true},
		{"7002", "7001", 7000, 7002, false, true},
		// 0 is off, whatever the ones after it say.
		{"", "0", 7000, 0, false, true},
		{"0", "7001", 7000, 0, false, true},
		{"", "x", 0, 0, true, false},
		{"x", "7001", 0, 0, true, false},
		{"70000", "", 0, 0, true, false},
		{"-1", "", 0, 0, true, false},
	} {
		got, asked, err := app.ResolveProfilePort(c.flag, c.env, c.file)
		if got != c.want || (err != nil) != c.bad || asked != (c.asked && !c.bad) {
			t.Errorf("%+v: %d, asked %t, %v", c, got, asked, err)
		}
	}

	useProgramGlobals(t)
	logs := captureLog(t)
	// The port is found free and then bound again, which another program may
	// take in between: the profiler reports that, and the next port is tried.
	var host *app.Host
	var port int
	for attempt := 1; ; attempt++ {
		free, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port = free.Addr().(*net.TCPAddr).Port
		_ = free.Close()
		logs.Clear()
		host = app.NewHost(app.HostOptions{Listen: app.ListenOff, ProfilePort: port, ConfigDir: t.TempDir()})
		if err := host.Serve(); err != nil {
			t.Fatal(err)
		}
		if logs.Count("profiling is off") == 0 {
			break
		}
		host.Close()
		if attempt == 5 {
			t.Fatal("no free port to profile on")
		}
	}
	t.Cleanup(host.Close)
	fetch := func(hostHeader string) int {
		req, _ := http.NewRequest("GET", "http://127.0.0.1:"+strconv.Itoa(port)+"/debug/pprof/cmdline", nil)
		req.Host = hostHeader
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if code := fetch("127.0.0.1"); code != 200 {
		t.Errorf("pprof: %d", code)
	}
	if code := fetch("evil.example"); code != 403 {
		t.Errorf("foreign Host: %d", code)
	}
	// A config that sets another port changes nothing while it runs: it is
	// warned of, and nothing listens on that port.
	logs.Clear()
	if err := host.Start(context.Background(), []byte("ACARSProcessorSettings: {ProfilingPort: 1}\nSteps: []\n"), t.TempDir(), "file.yaml"); err != nil {
		t.Fatal(err)
	}
	if logs.Count("ProfilingPort is deprecated") != 1 {
		t.Error("a ProfilingPort in a file was not warned of")
	}
	if conn, err := net.DialTimeout("tcp", "127.0.0.1:1", time.Second); err == nil {
		_ = conn.Close()
		t.Error("the port in the file is listened on")
	}
	host.Stop()
	if code := fetch("127.0.0.1"); code != 200 {
		t.Errorf("pprof after a restart: %d", code)
	}
	// Only the main server's address is not the profiler's.
	if host.Addr() != "" {
		t.Errorf("the server is off but listens on %s", host.Addr())
	}
}

// brokenDBConfig is a config whose database opens but cannot be migrated, so
// that a run fails after the database is open.
func brokenDBConfig(t *testing.T, dir string) []byte {
	t.Helper()
	path := filepath.Join(dir, "broken.db")
	testutil.OpenDB(t, path)
	if err := core.DB.Exec("CREATE VIEW acars_messages AS SELECT 1 AS id").Error; err != nil {
		t.Fatal(err)
	}
	sqlDB, err := core.DB.DB()
	if err != nil {
		t.Fatal(err)
	}
	_ = sqlDB.Close()
	return []byte("ACARSProcessorSettings: {LogLevel: warn, Database: {Enabled: true, Type: sqlite, SQLiteDatabasePath: " + filepath.ToSlash(path) + "}}\nSteps: []\n")
}

// tcpSink accepts connections and collects the lines sent over them.
type tcpSink struct {
	Address  string
	Lines    chan string
	listener net.Listener
	running  sync.WaitGroup
	mu       sync.Mutex
	conns    []net.Conn
}

func newTCPSink(t *testing.T) *tcpSink {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &tcpSink{Address: listener.Addr().String(), Lines: make(chan string, 100), listener: listener}
	s.running.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns = append(s.conns, conn)
			s.mu.Unlock()
			s.running.Go(func() {
				scanner := bufio.NewScanner(conn)
				scanner.Buffer(nil, 1<<20)
				for scanner.Scan() {
					select {
					case s.Lines <- scanner.Text():
					default:
					}
				}
			})
		}
	})
	t.Cleanup(s.Close)
	return s
}

// Close ends the listener and every connection, and waits for them.
func (s *tcpSink) Close() {
	_ = s.listener.Close()
	s.mu.Lock()
	for _, c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()
	s.running.Wait()
}

// capturedLog keeps what is logged, for a test that asserts on a warning.
type capturedLog struct {
	mu       sync.Mutex
	messages []string
}

func (*capturedLog) Levels() []log.Level { return log.AllLevels }
func (c *capturedLog) Fire(e *log.Entry) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.messages = append(c.messages, e.Message)
	return nil
}

// Count is how many messages hold text.
func (c *capturedLog) Count(text string) (n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, m := range c.messages {
		if strings.Contains(m, text) {
			n++
		}
	}
	return n
}

func (c *capturedLog) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.messages = nil
}

// captureLog collects the log for the rest of the test, at warning level at
// least, and puts the hooks back after it.
func captureLog(t *testing.T) *capturedLog {
	t.Helper()
	c := &capturedLog{}
	old := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	oldLevel := log.GetLevel()
	log.AddHook(c)
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(old); log.SetLevel(oldLevel) })
	return c
}

// waitFor polls until ok, or fails the test.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// cached are the watchlist copies in dir, whose names carry a mark of the
// address they came from.
func cached(dir string) []string {
	found, _ := filepath.Glob(filepath.Join(dir, "list-*.csv"))
	return found
}

// A start that fails after the database is open closes it, keeps the server up
// with the reason, and a good config then starts a run that leaves no
// goroutine behind.
func TestFailedRunStartThenGoodStart(t *testing.T) {
	useProgramGlobals(t)
	webhook := testutil.NewFakeServer(t)
	dir := t.TempDir()
	bad := brokenDBConfig(t, dir)
	before := goleak.IgnoreCurrent()
	host := servedHost(t, false)
	shutdown := core.Shutdown()
	if err := host.Start(context.Background(), bad, dir, "bad.yaml"); err == nil || !strings.Contains(err.Error(), "unable to migrate") {
		t.Fatalf("start: %v", err)
	}
	if state, lines := host.State(); state != app.RunFailed || len(lines) == 0 {
		t.Errorf("after the failure: %s %q", state, lines)
	}
	if sqlDB, err := core.DB.DB(); err != nil || sqlDB.Ping() == nil {
		t.Error("the database of the failed start is still open")
	}
	if core.Shutdown() != shutdown {
		t.Error("a failed start left its own shutdown context in place")
	}
	// The config is committed before the run starts, so that the log and the
	// failed page go by it.
	if len(config.Active.Steps) != 0 || !core.Settings.Database.Enabled {
		t.Errorf("the failed config is not the one committed: %d steps, database enabled %v", len(config.Active.Steps), core.Settings.Database.Enabled)
	}
	if code, _, err := healthz(host); err != nil || code != http.StatusServiceUnavailable {
		t.Errorf("/healthz after the failure: %d %v", code, err)
	}

	if err := host.Start(context.Background(), webhookConfig(webhook.URL, 1), t.TempDir(), "good.yaml"); err != nil {
		t.Fatal(err)
	}
	if state, lines := host.State(); state != app.RunRunning || len(lines) != 0 {
		t.Errorf("after the good start: %s %q", state, lines)
	}
	if code, body, err := healthz(host); err != nil || code != http.StatusOK {
		t.Errorf("/healthz while running: %d %q %v", code, body, err)
	}
	if len(config.Active.Steps) != 1 || core.Settings.Database.Enabled {
		t.Errorf("the good config is not the one committed: %d steps, database enabled %v", len(config.Active.Steps), core.Settings.Database.Enabled)
	}
	sendOne(t, host, webhook)
	host.Stop()
	host.Close()
	webhook.CloseClientConnections()
	if err := goleak.Find(before, goleak.IgnoreAnyFunction("github.com/dlclark/regexp2/v2.runClock")); err != nil {
		t.Errorf("goroutines left after a failed start and a good one: %v", err)
	}
}

// A Stop that comes while a Start is still blocking waits for it, then ends
// what it started, and the next Start works. The start is held up by a write
// lock on the database, which it waits for.
func TestStopDuringBlockedStart(t *testing.T) {
	useProgramGlobals(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "locked.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	holder, err := sql.Open("sqlite3", core.SqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Close() }()
	lock, err := holder.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Exec("CREATE TABLE holder (x)"); err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if !released {
			released = true
			_ = lock.Rollback()
		}
	}
	defer release()
	blocking := "ACARSProcessorSettings: {LogLevel: warn, Database: {Enabled: true, Type: sqlite, SQLiteDatabasePath: " + filepath.ToSlash(path) + "}}\nSteps: []\n"
	host := servedHost(t, false)
	started := make(chan error, 1)
	go func() { started <- host.Start(context.Background(), []byte(blocking), dir, "blocking.yaml") }()
	select {
	case err := <-started:
		t.Fatalf("the start did not wait for the lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	stopped := make(chan struct{})
	go func() { host.Stop(); close(stopped) }()
	select {
	case <-stopped:
		t.Fatal("Stop returned while the start was blocking")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case err := <-started:
		if err != nil {
			t.Errorf("the blocked start: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the start did not return")
	}
	select {
	case <-stopped:
	case <-time.After(15 * time.Second):
		t.Fatal("Stop did not return")
	}
	if host.Run() != nil {
		t.Error("a run is left after Stop")
	}
	if state, _ := host.State(); state != app.RunStopped {
		t.Errorf("state %s", state)
	}
	_ = holder.Close()
	if err := host.Start(context.Background(), []byte("Steps: []\n"), t.TempDir(), "good.yaml"); err != nil {
		t.Fatal(err)
	}
	if state, _ := host.State(); state != app.RunRunning {
		t.Errorf("state %s after a later start", state)
	}
	host.Stop()
}

// Messages are what was logged.
func (c *capturedLog) Messages() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.messages...)
}

// Start reads the caller's notices and adds nothing to the array behind them.
func TestStartLeavesTheCallersNoticesAlone(t *testing.T) {
	useProgramGlobals(t)
	host := servedHost(t, false)
	spare := make([]string, 1, 8)
	spare[0] = "made up notice"
	// A deprecated key gives the start a warning of its own to add.
	data := []byte("ACARSProcessorSettings: {HTTPServer: {Address: '127.0.0.1:0'}}\nSteps: []\n")
	if err := host.Start(context.Background(), data, t.TempDir(), "the config", spare...); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	if extra := spare[:cap(spare)][1]; extra != "" {
		t.Errorf("Start wrote %q after the caller's notices", extra)
	}
}
