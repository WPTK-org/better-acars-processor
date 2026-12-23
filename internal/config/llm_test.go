package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// A relative APIKeyFile starts at the config file's folder, as file: does.
func TestLLMKeyFileIsBesideTheConfig(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "key"), []byte("made-up"), 0o600); err != nil {
		t.Fatal(err)
	}
	absolute := filepath.Join(dir, "elsewhere")
	loaded, _, err := config.Parse([]byte(`
Steps:
  - Filter: {LLM: {Provider: openai, Model: m, UserPrompt: x, APIKeyFile: key, MessageTextLeavesThisMachine: true}}
    Annotate: {LLM: {URL: "http://127.0.0.1:1/v1", Model: m, UserPrompt: x, APIKeyFile: '`+absolute+`'}}
`), dir, config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	step := loaded.Config.Steps[0]
	if !step.Filter.LLM.Configured() || step.Filter.LLM.URL != "" {
		t.Errorf("filter %+v", step.Filter.LLM)
	}
	if got := step.Filter.LLM.APIKeyFile; got != filepath.Join(dir, "key") {
		t.Errorf("relative: %q", got)
	}
	if got := step.Annotate.LLM.APIKeyFile; got != absolute {
		t.Errorf("absolute: %q", got)
	}
}
