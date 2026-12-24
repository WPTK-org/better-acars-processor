package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// runUntilServing starts the program and waits for its web server. It returns
// the address and a function that stops the program and returns its exit code.
func runUntilServing(t *testing.T, logs *capturedLog) (address string, stop func() int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	exit := make(chan int, 1)
	go func() { exit <- app.RunProgram(ctx, false, "") }()
	serving := regexp.MustCompile(`web interface on http://(\S+)`)
	waitFor(t, "the web server", func() bool {
		logs.mu.Lock()
		defer logs.mu.Unlock()
		for _, m := range logs.messages {
			if found := serving.FindStringSubmatch(m); found != nil {
				address = found[1]
				return true
			}
		}
		return false
	})
	return address, func() int {
		cancel()
		select {
		case code := <-exit:
			return code
		case <-time.After(15 * time.Second):
			t.Fatal("the program did not end")
			return -1
		}
	}
}

// A file whose HTTPServer.Address is not an address is refused, and the page
// that says so is served on the default address.
func TestBadFileAddressStillServesFailedPage(t *testing.T) {
	const content = "ACARSProcessorSettings: {HTTPServer: {Address: 'not an address'}}\nSteps: []\n"
	useStartFlags(t, content)
	logs := captureLog(t)
	log.SetLevel(log.InfoLevel)
	oldDefault := app.DefaultListen
	t.Cleanup(func() { app.DefaultListen = oldDefault })
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	want := free.Addr().String()
	_ = free.Close()
	app.DefaultListen = want

	lines, exit := app.CheckBytes([]byte(content), t.TempDir(), "the config")
	if exit != config.ExitConfig || !strings.Contains(strings.Join(lines, "\n"), "not an address") {
		t.Errorf("check: exit %d, lines %q", exit, lines)
	}

	address, stop := runUntilServing(t, logs)
	if address != want {
		t.Errorf("served on %q, want the default %q", address, want)
	}
	var code int
	var text []byte
	waitFor(t, "the failed start to show", func() bool {
		resp, err := http.Get("http://" + address + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		text, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		code = resp.StatusCode
		return code != http.StatusOK
	})
	if code != http.StatusServiceUnavailable {
		t.Errorf("/healthz: %d %q", code, text)
	}
	// The lines that name the refused address are for a session; the check
	// above names it for the owner.
	if strings.Contains(string(text), "not an address") {
		t.Errorf("/healthz tells a visitor with no session what is wrong: %q", text)
	}
	// A session sees the line.
	codeText, err := os.ReadFile(filepath.Join(filepath.Dir(core.ConfigFilePath), "setup-code.txt"))
	if err != nil {
		t.Fatal(err)
	}
	setup, _ := json.Marshal(map[string]string{"code": strings.TrimSpace(string(codeText)), "password": "a made-up password 123"})
	resp, err := http.Post("http://"+address+"/api/setup", "application/json", bytes.NewReader(setup))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || len(resp.Cookies()) == 0 {
		t.Fatalf("setup: %d, %d cookies", resp.StatusCode, len(resp.Cookies()))
	}
	req, _ := http.NewRequest("GET", "http://"+address+"/healthz", nil)
	req.AddCookie(resp.Cookies()[0])
	seen, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	withSession, _ := io.ReadAll(seen.Body)
	_ = seen.Body.Close()
	if seen.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(withSession), "not an address") {
		t.Errorf("/healthz with a session: %d %q, want the line that names the bad address", seen.StatusCode, withSession)
	}
	if got := stop(); got != 0 {
		t.Errorf("exit %d", got)
	}
}

// A port that -profile-port asks for and cannot be had ends the start, naming
// the port. The same port in the file only warns: a file must not be able to
// stop the program this way.
func TestProfilePortFlagBindFailureStopsStart(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	port := taken.Addr().(*net.TCPAddr).Port

	t.Run("flag", func(t *testing.T) {
		useStartFlags(t, "Steps: []\n")
		logs := captureLog(t)
		app.ListenFlag, app.ProfilePortFlag = "127.0.0.1:0", fmt.Sprint(port)
		if code := app.RunProgram(context.Background(), false, ""); code != 1 {
			t.Errorf("exit %d", code)
		}
		if logs.Count(fmt.Sprint(port)) == 0 {
			t.Errorf("no message names port %d", port)
		}
	})
	t.Run("variable", func(t *testing.T) {
		useStartFlags(t, "Steps: []\n")
		logs := captureLog(t)
		app.ListenFlag = "127.0.0.1:0"
		t.Setenv(app.ProfilePortEnv, fmt.Sprint(port))
		if code := app.RunProgram(context.Background(), false, ""); code != 1 {
			t.Errorf("exit %d", code)
		}
		if logs.Count(fmt.Sprint(port)) == 0 {
			t.Errorf("no message names port %d", port)
		}
	})
	t.Run("file", func(t *testing.T) {
		useStartFlags(t, fmt.Sprintf("ACARSProcessorSettings: {ProfilingPort: %d}\nSteps: []\n", port))
		logs := captureLog(t)
		log.SetLevel(log.InfoLevel)
		app.ListenFlag = "127.0.0.1:0"
		_, stop := runUntilServing(t, logs)
		if logs.Count("profiling is off") == 0 {
			t.Error("no warning that profiling is off")
		}
		if got := stop(); got != 0 {
			t.Errorf("exit %d", got)
		}
	})
}

// A file that -c names and that is not there is a typing mistake, and stops the
// start. The variable may name the file that the first start is to make, as in
// examples/docker-compose.yml, so it and the usual places start with an empty
// config.
func TestAMissingConfigStopsOnlyAStartWithTheFlag(t *testing.T) {
	useStartFlags(t, "Steps: []\n")
	if err := os.Remove(core.ConfigFilePath); err != nil {
		t.Fatal(err)
	}
	app.ListenFlag = "127.0.0.1:0"
	logs := captureLog(t)
	log.SetLevel(log.InfoLevel)

	flags := flag.NewFlagSet("", flag.ContinueOnError)
	flags.String("c", "", "")
	if err := flags.Parse([]string{"-c", core.ConfigFilePath}); err != nil {
		t.Fatal(err)
	}
	restore := app.UseCommandLine(flags)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	code := app.RunProgram(ctx, false, "")
	restore()
	said := strings.Join(logs.messages, "\n")
	if code != config.ExitConfig || !strings.Contains(said, "not found") || strings.Contains(said, "web interface on") {
		t.Errorf("with -c: exit %d, and the log says\n%s", code, said)
	}

	_, stop := runUntilServing(t, logs)
	if code := stop(); code != 0 {
		t.Errorf("without -c: exit %d", code)
	}
}
