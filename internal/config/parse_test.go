package config_test

import (
	"errors"
	"io/fs"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"sigs.k8s.io/yaml"
)

const (
	parseConfigA = `
ACARSProcessorSettings:
  Timezone: America/New_York
  MessageQueueSize: 7
Steps:
  - Filter:
      Builtin:
        RequireRegexMatches: {Count: 1, Terms: ["MADE.UP"]}
`
	parseConfigB = `
Steps:
  - Filter:
      Builtin:
        RequireRegexMatches: {Count: 1, Terms: ["OTHER+"]}
  - Filter:
      Builtin:
        RequireAllRegexMatches: ["THIRD"]
`
)

func TestParseLeavesGlobals(t *testing.T) {
	var start config.Config
	if err := yaml.Unmarshal([]byte(parseConfigB), &start); err != nil {
		t.Fatal(err)
	}
	start.ACARSProcessorSettings.MessageQueueSize = 99
	testutil.UseConfig(t, start)
	oldRegexes := core.CompiledRegexes
	core.CompiledRegexes = core.PrecompiledRegex{}
	t.Cleanup(func() { core.CompiledRegexes = oldRegexes })
	settings := core.Settings
	settingsCopy := *core.Settings
	activeCopy := deepCopy(t, config.Active)

	for _, text := range []string{parseConfigA, parseConfigB} {
		if _, _, err := config.Parse([]byte(text), t.TempDir(), config.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	if core.Settings != settings || !reflect.DeepEqual(*core.Settings, settingsCopy) {
		t.Errorf("core.Settings changed: %+v", *core.Settings)
	}
	if !reflect.DeepEqual(deepCopy(t, config.Active), activeCopy) || len(config.Active.Steps) != 2 {
		t.Errorf("config.Active changed: %+v", config.Active)
	}
	if len(core.CompiledRegexes) != 0 {
		t.Errorf("core.CompiledRegexes changed: %v", core.CompiledRegexes)
	}
}

// deepCopy copies a config by a YAML round trip, so a shared slice is not
// followed by the copy.
func deepCopy(t *testing.T, c config.Config) (out config.Config) {
	t.Helper()
	data, err := yaml.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestParseTwiceIsIndependent(t *testing.T) {
	dir := t.TempDir()
	a, _, err := config.Parse([]byte(parseConfigA), dir, config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := config.Parse([]byte(parseConfigB), dir, config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := a.Config.ACARSProcessorSettings.Timezone; got != "America/New_York" {
		t.Errorf("first Timezone = %q", got)
	}
	if got := b.Config.ACARSProcessorSettings; got.Timezone != "" || got.MessageQueueSize == 7 {
		t.Errorf("the second config kept settings of the first: %+v", got)
	}
	if len(a.Config.Steps) != 1 || len(b.Config.Steps) != 2 {
		t.Errorf("steps = %d and %d, want 1 and 2", len(a.Config.Steps), len(b.Config.Steps))
	}
	if a.Regexes["MADE.UP"] == nil || a.Regexes["OTHER+"] != nil {
		t.Errorf("first regexes = %v", a.Regexes)
	}
	if b.Regexes["OTHER+"] == nil || b.Regexes["THIRD"] == nil || b.Regexes["MADE.UP"] != nil {
		t.Errorf("second regexes = %v", b.Regexes)
	}
}

// Commit is the one place that installs a parsed config.
func TestCommitInstalls(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	old := core.CompiledRegexes
	t.Cleanup(func() { core.CompiledRegexes = old })
	loaded, _, err := config.Parse([]byte(parseConfigA), t.TempDir(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	config.Commit(loaded)
	if core.Settings.Timezone != "America/New_York" || len(config.Active.Steps) != 1 || core.CompiledRegexes["MADE.UP"] == nil {
		t.Errorf("not installed: %+v, %v", config.Active, core.CompiledRegexes)
	}
}

func TestParseSandboxReadsNoSecretFile(t *testing.T) {
	text := "ACARSProcessorSettings:\n  Database:\n    ConnectionString: file:" + filepath.Join(t.TempDir(), "missing") + "\n"
	if _, _, err := config.Parse([]byte(text), t.TempDir(), config.Options{}); err == nil || !strings.Contains(err.Error(), "cannot read the secret file") {
		t.Fatalf("without Sandbox: error = %v, want the unreadable file", err)
	}
	loaded, _, err := config.Parse([]byte(text), t.TempDir(), config.Options{Sandbox: true})
	if err != nil {
		t.Fatalf("with Sandbox: %v", err)
	}
	if got := loaded.Config.ACARSProcessorSettings.Database.ConnectionString; !strings.HasPrefix(got, "file:") {
		t.Errorf("ConnectionString = %q, want the file: text left as written", got)
	}
}

func TestMissingFileIsEmptyWithNotice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if _, _, err := config.ReadFile(path, false); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error = %v, want not found", err)
	}
	data, warnings, err := config.ReadFile(path, true)
	if err != nil || len(data) != 0 {
		t.Fatalf("data %q, error %v", data, err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "not found") {
		t.Errorf("warnings = %q, want one notice", warnings)
	}
	loaded, _, err := config.Parse(data, filepath.Dir(path), config.Options{})
	if err != nil || len(loaded.Config.Steps) != 0 {
		t.Errorf("empty config: %+v, %v", loaded.Config, err)
	}
}
