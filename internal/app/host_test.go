package app_test

import (
	"context"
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

// servedHost starts a Host's web server on a port the system gives, and closes
// it at the end of the test.
func servedHost(t *testing.T, interactive bool) *app.Host {
	t.Helper()
	host := app.NewHost(app.HostOptions{Listen: "127.0.0.1:0", Interactive: interactive, ConfigDir: t.TempDir()})
	if err := host.Serve(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Close)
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
		contexts = append(contexts, core.ShutdownContext)
		host.Stop()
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
// webhook.
func TestRunRestartLeaksNothing(t *testing.T) {
	useProgramGlobals(t)
	webhook := testutil.NewFakeServer(t)
	list := testutil.NewFakeServer(t)
	list.Respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "$ICAO,$Registration,$Operator,$Type,$ICAO Type,#CMPG,$Tag 1,$#Tag 2,$#Tag 3,Category,$#Link\nABC123,G-ABCD,Made Up Air,Made Up 1,MU1,Mil,Tag One,,,Other,\n")
	}
	broker := testutil.NewFakeBroker(t)
	forward := testutil.NewFakeServer(t) // not a TCP service for the program, but something to dial
	dir := t.TempDir()
	config := `
ACARSProcessorSettings: {LogLevel: warn}
Steps:
  - Annotate:
      Watchlist: {URL: ` + list.URL + `, CacheFile: ` + filepath.ToSlash(filepath.Join(dir, "list.csv")) + `, RefreshHours: 1}
    Send:
      Webhook: {URL: ` + webhook.URL + `, Method: POST, PayloadGoTemplate: x}
      MQTT: {Broker: ` + broker.Address + `, TopicPrefix: leak}
      Forward: {Address: ` + strings.TrimPrefix(forward.URL, "http://") + `, Protocol: tcp}
`
	host := servedHost(t, false)
	for range 2 {
		if err := host.Start(context.Background(), []byte(config), dir, "leak config"); err != nil {
			t.Fatal(err)
		}
		sendOne(t, host, webhook)
		host.Stop()
	}
	host.Close()
	if err := goleak.Find(goleak.IgnoreAnyFunction("github.com/dlclark/regexp2/v2.runClock"), goleak.IgnoreCurrent()); err != nil {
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
	if code, body, err := healthz(host); err != nil || code != http.StatusServiceUnavailable || !strings.Contains(body, "error: ") {
		t.Errorf("/healthz: %d %q %v", code, body, err)
	}
	for _, path := range []string{"/api/messages", "/metrics"} {
		resp, err := http.Get("http://" + host.Addr() + path)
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
		flag       int
		env        string
		file, want int
		bad        bool
	}{
		{0, "", 0, 0, false},
		{0, "", 7000, 7000, false},
		{0, "7001", 7000, 7001, false},
		{7002, "7001", 7000, 7002, false},
		{0, "x", 0, 0, true},
		{70000, "", 0, 0, true},
	} {
		got, err := app.ResolveProfilePort(c.flag, c.env, c.file)
		if got != c.want || (err != nil) != c.bad {
			t.Errorf("%+v: %d, %v", c, got, err)
		}
	}

	useProgramGlobals(t)
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	_ = free.Close()
	host := app.NewHost(app.HostOptions{Listen: app.ListenOff, ProfilePort: port})
	if err := host.Serve(); err != nil {
		t.Fatal(err)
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
	// A config that sets another port changes nothing while it runs.
	if err := host.Start(context.Background(), []byte("ACARSProcessorSettings: {ProfilingPort: 1}\nSteps: []\n"), t.TempDir(), "file.yaml"); err != nil {
		t.Fatal(err)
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
