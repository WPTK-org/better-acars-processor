package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// settingsOf is the program settings of an effective view.
func settingsOf(t *testing.T, view config.FileView) map[string]any {
	t.Helper()
	effective, ok := view.Effective.(map[string]any)
	if !ok {
		t.Fatalf("no effective view: %v", view.Effective)
	}
	settings, ok := effective["ACARSProcessorSettings"].(map[string]any)
	if !ok {
		t.Fatalf("no program settings in %v", effective)
	}
	return settings
}

// A view reads no secret file: a path on another machine, a file that does not
// exist and a file that does all leave the effective view in place, showing the
// reference as it is written and nothing the file holds.
func TestEffectiveViewReadsNoSecretFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hook"), []byte("canary-file-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		`\\canary-server\share\hook`,
		`//canary-server/share/hook`,
		`missing-file`,
		`hook`,
	} {
		data := []byte("Steps:\n  - Send:\n      Discord: {URL: 'file:" + path + "'}\n")
		view := config.View(data, filepath.Join(dir, "no-such-folder"))
		if view.Effective == nil {
			t.Errorf("%s: no effective view", path)
			continue
		}
		body := everything(t, view)
		if strings.Contains(body, "canary-file-content") {
			t.Errorf("%s: the view holds the file's content", path)
		}
		if !strings.Contains(body, "file:") {
			t.Errorf("%s: the view does not show the reference text", path)
		}
	}
	// A folder where the file is: what was read there would be shown.
	view := config.View([]byte("Steps:\n  - Send:\n      Discord: {URL: 'file:hook'}\n"), dir)
	if strings.Contains(everything(t, view), "canary-file-content") {
		t.Error("the view holds the file's content")
	}
}

// Whether a config is valid is for the checks to say: a wrong option does not
// remove the effective view. Only a file that cannot be read at all has none.
func TestEffectiveViewForInvalidConfig(t *testing.T) {
	view := config.View([]byte("ACARSProcessorSettings:\n  LogLevel: loud\n"), t.TempDir())
	if got := settingsOf(t, view)["LogLevel"]; got != "loud" {
		t.Errorf("LogLevel = %v", got)
	}
	if view := config.View([]byte("ACARSProcessorSettings: [unclosed\n"), t.TempDir()); view.Effective != nil {
		t.Errorf("a file that is not YAML has an effective view: %v", view.Effective)
	}
}

// With a reference somewhere in the file, a text the file does not write that
// is its default is shown as that default, not as a hidden secret.
func TestEffectiveViewShowsDefaultsNextToReference(t *testing.T) {
	t.Setenv("BAP_TEST_ADDR", "https://example.invalid/hook")
	view := config.View([]byte("Steps:\n  - Send:\n      Discord: {URL: '${BAP_TEST_ADDR}'}\n"), t.TempDir())
	settings := settingsOf(t, view)
	for name, want := range map[string]string{"LogLevel": "info", "LogFormat": "text"} {
		if settings[name] != want {
			t.Errorf("%s = %v, want %s", name, settings[name], want)
		}
	}
	if body := everything(t, view); strings.Contains(body, "example.invalid") {
		t.Errorf("the view holds what the variable holds: %s", body)
	}
}

// A key a variable adds is shown when its value is the default, and hidden when
// it is anything else.
func TestEffectiveViewInjectedDefault(t *testing.T) {
	data := []byte("ACARSProcessorSettings: {LogFormat: \"${BAP_TEST_V}\"}\n")
	t.Setenv("BAP_TEST_V", `text", "LogLevel": "info`)
	if got := settingsOf(t, config.View(data, t.TempDir()))["LogLevel"]; got != "info" {
		t.Errorf("an injected default: LogLevel = %v", got)
	}
	t.Setenv("BAP_TEST_V", `text", "LogLevel": "debug`)
	if got := settingsOf(t, config.View(data, t.TempDir()))["LogLevel"]; got == "debug" {
		t.Errorf("an injected value is shown: LogLevel = %v", got)
	}
}
