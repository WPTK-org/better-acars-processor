package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// ownLayoutExternal is a config folder with auth.json in it, as the config file
// the program was started with is in it.
func ownLayoutExternal(t *testing.T) (dir string, config string) {
	t.Helper()
	dir = t.TempDir()
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	config = filepath.Join(dir, "config.yaml")
	core.ConfigFilePath = config
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, config
}
