package test_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// -log sends the log, without escape codes, to a file.
func TestLogFlag(t *testing.T) {
	dir := t.TempDir()
	program := buildProgram(t, dir)
	config := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(config, []byte("ACARSProcessorSettings: {ColorOutput: true, ProfilingPort: -1}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(dir, "program.log")
	cmd := exec.Command(program, "-listen", "off", "-c", config, "-log", logFile)
	cmd.Dir = dir
	out, _ := cmd.CombinedOutput()
	if code := cmd.ProcessState.ExitCode(); code != 78 {
		t.Errorf("exit %d, want 78", code)
	}
	logged, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logged), "ProfilingPort") || strings.Contains(string(logged), "\x1b") {
		t.Errorf("log file holds %q", logged)
	}
	if len(out) != 0 {
		t.Errorf("also printed: %q", out)
	}
}
