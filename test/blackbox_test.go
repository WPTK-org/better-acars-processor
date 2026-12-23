package test_test

// This test builds the real program and uses only what a user can: the command
// line, the config file, stdin and HTTP. It must keep passing unchanged when
// the code is restructured, so apart from finding the sources it must not use any
// of the program's code.

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}

// buildProgram builds the program into dir and returns its path.
func buildProgram(t *testing.T, dir string) string {
	t.Helper()
	program := filepath.Join(dir, "acars-processor")
	if runtime.GOOS == "windows" {
		program += ".exe"
	}
	// Read main.go so that a change to it reruns a cached pass: nothing here
	// imports it.
	testutil.ReadFile(t, testutil.Repo("main.go"))
	build := exec.Command("go", "build", "-p", "2", "-o", program, ".")
	build.Dir = testutil.Repo(".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %s\n%s", err, out)
	}
	return program
}

func TestCheckFlag(t *testing.T) {
	dir := t.TempDir()
	program := buildProgram(t, dir)
	for name, c := range map[string]struct {
		config string // none if empty
		exit   int
		want   string
	}{
		"good with a warning": {"Stepz: []\n", 0, "warning: line 1: Stepz is not a setting"},
		"bad value":           {"Steps:\n  - Filter: {Builtin: {RequireAllRegexMatches: ['(']}}\n", 78, "error: "},
		"no file":             {"", 78, "not found"},
	} {
		path := filepath.Join(dir, name+".yaml")
		if c.config != "" {
			if err := os.WriteFile(path, []byte(c.config), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(program, "-check", "-c", path)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != c.exit {
			t.Errorf("%s: exit %d (%v), want %d\n%s", name, code, err, c.exit, out)
		}
		if !strings.Contains(string(out), c.want) {
			t.Errorf("%s: output lacks %q:\n%s", name, c.want, out)
		}
	}
}

func TestProgramFromStdinToWebhook(t *testing.T) {
	bodies := make(chan string, 10)
	webhook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies <- string(body)
	}))
	defer webhook.Close()

	dir := t.TempDir()
	program := buildProgram(t, dir)

	config := filepath.Join(dir, "config.yaml")
	err := os.WriteFile(config, []byte(`
ACARSProcessorSettings:
  ColorOutput: false
  Database:
    Enabled: true
    Type: sqlite
    SQLiteDatabasePath: '`+filepath.ToSlash(filepath.Join(dir, "messages.db"))+`'
Steps:
  - Send:
      Webhook:
        URL: `+webhook.URL+`
        Method: POST
        PayloadGoTemplate: '{{ index . "ACARSProcessor.TailCode" }}|{{ index . "ACARSProcessor.MessageText" }}'
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	logs := &output{}
	cmd := exec.Command(program, "-i", "-c", config)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = logs, logs
	// Nothing outside this machine is reachable: requests go to a proxy
	// nobody listens on. Loopback addresses never use a proxy.
	cmd.Env = append(os.Environ(),
		"ACARS_PROCESSOR_LISTEN=127.0.0.1:0",
		"HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1",
		"http_proxy=http://127.0.0.1:1", "https_proxy=http://127.0.0.1:1",
		"NO_PROXY=", "no_proxy=")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Kill rather than close stdin and wait for the program to leave.
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait() // reports the kill
	}()

	for _, message := range []struct{ line, want string }{
		{
			`{"timestamp":1760000000.5,"station_id":"TEST-STATION","freq":131.55,"label":"H1","tail":".N00001","flight":"XX0001","text":"MADE UP ACARS MESSAGE"}`,
			"N00001|MADE UP ACARS MESSAGE",
		},
		{
			`{"vdl2":{"freq":136975000,"station":"TEST-STATION","t":{"sec":1760000001},"avlc":{"acars":{"reg":".N00002","label":"H1","flight":"XX0002","msg_text":"MADE UP VDLM2 MESSAGE"}}}}`,
			"N00002|MADE UP VDLM2 MESSAGE",
		},
	} {
		if _, err := io.WriteString(stdin, message.line+"\n"); err != nil {
			t.Fatalf("%s\n%s", err, logs)
		}
		select {
		case got := <-bodies:
			if strings.TrimSpace(got) != message.want {
				t.Errorf("webhook got %q, want %q", got, message.want)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("the webhook got nothing\n%s", logs)
		}
	}
}

// A quiet LogLevel does not hide why the program will not start.
func TestConfigErrorsAlwaysShown(t *testing.T) {
	dir := t.TempDir()
	program := buildProgram(t, dir)
	for _, level := range []string{"fatal", "panic"} {
		path := filepath.Join(dir, level+".yaml")
		config := "ACARSProcessorSettings: {LogLevel: " + level + ", ProfilingPort: -1}\nStepz: []\n"
		if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		// With the web server on, the program would stay up to show the error.
		cmd := exec.Command(program, "-listen", "off", "-c", path)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != 78 {
			t.Errorf("%s: exit %d (%v), want 78", level, code, err)
		}
		for _, want := range []string{"ProfilingPort", "Stepz"} {
			if !strings.Contains(string(out), want) {
				t.Errorf("%s: output lacks %q:\n%s", level, want, out)
			}
		}
	}
}

// ACARS_PROCESSOR_CONFIG names the config file, and -c wins over it.
func TestConfigPathFromEnvironment(t *testing.T) {
	dir := t.TempDir()
	program := buildProgram(t, dir)
	named := filepath.Join(dir, "named.yaml")
	if err := os.WriteFile(named, []byte("Steps: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		env  string
		args []string
		exit int
	}{
		{named, []string{"-check"}, 0},
		{filepath.Join(dir, "missing.yaml"), []string{"-check"}, 78},
		{filepath.Join(dir, "missing.yaml"), []string{"-check", "-c", named}, 0},
	} {
		cmd := exec.Command(program, c.args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "ACARS_PROCESSOR_CONFIG="+c.env)
		out, err := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != c.exit {
			t.Errorf("%s %q: exit %d (%v), want %d\n%s", c.env, c.args, code, err, c.exit, out)
		}
	}
}

// A mistyped replay must not turn into a live run that sends.
func TestReplayUsageErrors(t *testing.T) {
	dir := t.TempDir()
	program := buildProgram(t, dir)
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("Steps: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-replay", ""},
		{"-replay="},
		{"saved.jsonl", "-dry-run"},
		{"-dry-run", "saved.jsonl"},
		{"-takedown", ""},
		{"-takedown", "1/Discord/1", "-dry-run"},
	} {
		// A live run would not end by itself.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		cmd := exec.CommandContext(ctx, program, append([]string{"-c", path}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		cancel()
		if code := cmd.ProcessState.ExitCode(); code != 2 || !strings.Contains(string(out), "Usage:") {
			t.Errorf("%q: exit %d (%v), want 2 and the usage\n%s", args, code, err, out)
		}
	}
}

// startServer starts the program with ACARS_PROCESSOR_LISTEN on a port the
// system gives, and returns where its server is, from its log.
func startServer(t *testing.T, dir, program string, args ...string) (address string, logs *output) {
	t.Helper()
	logs = &output{}
	cmd := exec.Command(program, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = logs, logs
	cmd.Env = append(os.Environ(), "ACARS_PROCESSOR_LISTEN=127.0.0.1:0", "ACARS_PROCESSOR_CONFIG=")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if _, rest, found := strings.Cut(logs.String(), "web interface on http://"); found {
			if address, _, found := strings.Cut(rest, "\""); found {
				return address, logs
			}
		}
	}
	t.Fatalf("the server did not start\n%s", logs)
	return "", logs
}

// Without a config file the program starts on an empty config and serves.
func TestStartsWithoutConfig(t *testing.T) {
	dir := t.TempDir()
	program := buildProgram(t, dir)
	empty := t.TempDir()
	address, logs := startServer(t, empty, program, "-c", filepath.Join(empty, "config.yaml"))
	resp, err := http.Get("http://" + address + "/healthz")
	if err != nil {
		t.Fatalf("%v\n%s", err, logs)
	}
	_ = resp.Body.Close()
	// The server answers before the config is read, so its notice comes a
	// moment after the first answer.
	const notice = "starting with an empty config"
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(logs.String(), notice) && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(logs.String(), notice) {
		t.Errorf("%d\n%s", resp.StatusCode, logs)
	}
}

// A config that cannot be used ends the program with 78 when it has no server
// to say why; with one, the program stays up and answers.
func TestBadConfigWithAndWithoutServer(t *testing.T) {
	dir := t.TempDir()
	program := buildProgram(t, dir)
	path := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(path, []byte("Stepz: []\nSteps: 5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(program, "-listen", "off", "-c", path)
	cmd.Dir = dir
	if out, _ := cmd.CombinedOutput(); cmd.ProcessState.ExitCode() != 78 {
		t.Errorf("-listen off: exit %d\n%s", cmd.ProcessState.ExitCode(), out)
	}
	address, logs := startServer(t, dir, program, "-c", path)
	// The server answers before the config is read, so the first answer may
	// still be a healthy one; wait for the failure to be recorded.
	var code int
	var body []byte
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		resp, err := http.Get("http://" + address + "/healthz")
		if err != nil {
			t.Fatalf("%v\n%s", err, logs)
		}
		body, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		code = resp.StatusCode
		if code != http.StatusOK || time.Now().After(deadline) {
			break
		}
	}
	if code != http.StatusServiceUnavailable || strings.TrimSpace(string(body)) != "not running" {
		t.Errorf("%d %s\n%s", code, body, logs)
	}
}

// The server answers a stranger only what is not data, and only to names it
// allows.
func TestServerEdge(t *testing.T) {
	dir := t.TempDir()
	program := buildProgram(t, dir)
	empty := t.TempDir()
	address, logs := startServer(t, empty, program, "-c", filepath.Join(empty, "config.yaml"))
	ask := func(path, host string) (int, http.Header, string) {
		req, _ := http.NewRequest("GET", "http://"+address+path, nil)
		if host != "" {
			req.Host = host
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%v\n%s", err, logs)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, resp.Header, string(body)
	}
	if status, _, body := ask("/api/messages", ""); status != http.StatusUnauthorized || strings.Contains(body, "[") {
		t.Errorf("/api/messages without a login: %d %s", status, body)
	}
	if status, _, body := ask("/healthz", ""); status != http.StatusOK || body != "ok\n" {
		t.Errorf("/healthz: %d %q", status, body)
	}
	if status, _, _ := ask("/healthz", "evil.example"); status != http.StatusMisdirectedRequest {
		t.Errorf("a foreign Host: %d", status)
	}
	_, header, _ := ask("/api/session", "")
	if !strings.Contains(header.Get("Content-Security-Policy"), "require-trusted-types-for 'script'") || header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers %v", header)
	}
}
