package config_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// A secret file written as a path on another machine, in any form Windows
// takes for one, is refused before any call reaches it, both when the config is
// parsed for a view and when it is shown. Nothing is opened.
func TestSecretFileOnAnotherMachineRefused(t *testing.T) {
	for _, path := range []string{
		`//canary-server/share/hook`,
		`\\canary-server\share\hook`,
		`\??\UNC\canary-server\share\hook`,
		`\\?\UNC\canary-server\share\hook`,
		`\\.\UNC\canary-server\share\hook`,
	} {
		data := []byte("Steps:\n  - Send:\n      Discord: {URL: 'file:" + path + "'}\n")
		_, _, err := config.Parse(data, t.TempDir(), config.Options{LocalSecretFiles: true})
		if err == nil || !strings.Contains(err.Error(), "on another machine") {
			t.Errorf("%s: err = %v", path, err)
		}
		if view := config.View(data, t.TempDir()); view.Effective != nil {
			t.Errorf("%s: a config that is refused has an effective view", path)
		}
	}
}
