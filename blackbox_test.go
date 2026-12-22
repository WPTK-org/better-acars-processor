package main_test

// This test builds the real program and uses only what a user can: the command
// line, the config file, stdin and HTTP. It must keep passing unchanged when
// the code is restructured, so it must not refer to anything in the package.

import (
	"bytes"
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

func TestProgramFromStdinToWebhook(t *testing.T) {
	bodies := make(chan string, 10)
	webhook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies <- string(body)
	}))
	defer webhook.Close()

	dir := t.TempDir()
	program := filepath.Join(dir, "acars-processor")
	if runtime.GOOS == "windows" {
		program += ".exe"
	}
	build := exec.Command("go", "build", "-p", "2", "-o", program, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %s\n%s", err, out)
	}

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
