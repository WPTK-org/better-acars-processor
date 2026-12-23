package app_test

import (
	"context"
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

// useStartFlags points the program at a config file with content, and puts
// back what it changes.
func useStartFlags(t *testing.T, content string) {
	t.Helper()
	useProgramGlobals(t)
	oldPath, oldListen, oldPort, oldLog := core.ConfigFilePath, app.ListenFlag, app.ProfilePortFlag, app.LogFilePath
	t.Cleanup(func() {
		core.ConfigFilePath, app.ListenFlag, app.ProfilePortFlag, app.LogFilePath = oldPath, oldListen, oldPort, oldLog
	})
	core.ConfigFilePath = filepath.Join(t.TempDir(), "config.yaml")
	app.LogFilePath, app.ListenFlag, app.ProfilePortFlag = "", "", 0
	t.Setenv(app.ListenEnv, "")
	t.Setenv(app.ProfilePortEnv, "")
	if err := os.WriteFile(core.ConfigFilePath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A replay starts no server, so an address that cannot be used does not fail it.
func TestReplayIgnoresTheListenAddress(t *testing.T) {
	useStartFlags(t, "Steps: []\n")
	captureLog(t)
	input := filepath.Join(t.TempDir(), "saved.jsonl")
	if err := os.WriteFile(input, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The replay opens its own database and leaves it to the caller.
	t.Cleanup(func() {
		if sqlDB, err := core.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	app.ListenFlag = "nonsense"
	if code := app.RunProgram(context.Background(), false, input); code != 0 {
		t.Errorf("replay with a bad -listen: exit %d", code)
	}
	// A run is not so lucky.
	if code := app.RunProgram(context.Background(), false, ""); code != config.ExitConfig {
		t.Errorf("a run with a bad -listen: exit %d", code)
	}
}

// A replay is quiet for each message, unless LogPrompts asks to see the calls.
func TestReplayKeepsTheLevelForLogPrompts(t *testing.T) {
	for settings, want := range map[string]log.Level{
		"Steps: []\n": log.WarnLevel,
		"ACARSProcessorSettings: {LLM: {LogPrompts: true}}\nSteps: []\n": log.InfoLevel,
	} {
		useStartFlags(t, settings)
		captureLog(t)
		// Only a dry run asks a model.
		core.DryRun = true
		t.Cleanup(func() { core.DryRun = false })
		input := filepath.Join(t.TempDir(), "saved.jsonl")
		if err := os.WriteFile(input, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if code := app.RunProgram(context.Background(), false, input); code != 0 {
			t.Fatalf("exit %d", code)
		}
		if got := log.GetLevel(); got != want {
			t.Errorf("%q: level %v, want %v", settings, got, want)
		}
		if sqlDB, err := core.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}
}

// A failed bind ends the program without leaving the profiler listening.
func TestFailedBindClosesProfiler(t *testing.T) {
	useStartFlags(t, "Steps: []\n")
	logs := captureLog(t)
	log.SetLevel(log.InfoLevel)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	app.ListenFlag = taken.Addr().String()
	for attempt := 1; ; attempt++ {
		free, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := free.Addr().(*net.TCPAddr).Port
		_ = free.Close()
		app.ProfilePortFlag = port
		logs.Clear()
		if code := app.RunProgram(context.Background(), false, ""); code != 1 {
			t.Fatalf("exit %d", code)
		}
		if logs.Count("Enabling debug profiling") == 0 {
			// Another program took the port first.
			if attempt == 5 {
				t.Fatal("the profiler never started")
			}
			continue
		}
		// Closing ends the listener a moment after the program has returned.
		waitFor(t, "the profiler to stop listening", func() bool {
			conn, err := net.DialTimeout("tcp", free.Addr().String(), time.Second)
			if err == nil {
				_ = conn.Close()
			}
			return err != nil
		})
		return
	}
}

// A file that cannot be used still says where the server is, so that the page
// which says what is wrong can be reached there.
func TestBrokenFileKeepsItsAddress(t *testing.T) {
	useStartFlags(t, "ACARSProcessorSettings: {HTTPServer: {Address: '127.0.0.1:0'}}\nSteps:\n  - Filter: {Builtin: {RequireAllRegexMatches: ['(']}}\n")
	logs := captureLog(t)
	log.SetLevel(log.InfoLevel)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	exit := make(chan int, 1)
	go func() { exit <- app.RunProgram(ctx, false, "") }()
	serving := regexp.MustCompile(`serving health, metrics and recent messages on http://(\S+)`)
	var address string
	waitFor(t, "the web server", func() bool {
		for _, m := range logs.Messages() {
			if found := serving.FindStringSubmatch(m); found != nil {
				address = found[1]
				return true
			}
		}
		return false
	})
	// The server answers before the start has failed, so wait for the answer
	// that says why.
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
	if code != http.StatusServiceUnavailable || strings.TrimSpace(string(text)) != "not running" {
		t.Errorf("/healthz: %d %q", code, text)
	}
	stop()
	select {
	case code := <-exit:
		if code != 0 {
			t.Errorf("exit %d", code)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the program did not end")
	}
}

// What the file says of its server and profiler is read from a file that the
// loader refused too, and what cannot be read is left out.
func TestStartOnlyKeysOfARefusedFile(t *testing.T) {
	for name, c := range map[string]struct {
		file    string
		address string
		port    int
	}{
		"both":       {"ACARSProcessorSettings: {HTTPServer: {Address: '0.0.0.0:9'}, ProfilingPort: 7}\nStepz: 1\n", "0.0.0.0:9", 7},
		"neither":    {"Stepz: 1\n", "", 0},
		"not yaml":   {"{{{", "", 0},
		"wrong type": {"ACARSProcessorSettings: {HTTPServer: {Address: [1]}}\n", "", 0},
		"empty":      {"", "", 0},
	} {
		if address, port := app.StartOnlyKeys([]byte(c.file)); address != c.address || port != c.port {
			t.Errorf("%s: %q %d", name, address, port)
		}
	}
}
