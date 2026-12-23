package config

import (
	"strings"
	"testing"
)

// A secret file written as a path on another machine is refused before any
// call reaches it, when the config is parsed for a view, and still read when it
// is parsed to run.
func TestSecretFileOnAnotherMachineRefused(t *testing.T) {
	data := []byte("Steps:\n  - Send:\n      Discord: {URL: 'file://canary-server/share/hook'}\n")
	_, _, err := Parse(data, t.TempDir(), Options{LocalSecretFiles: true})
	if err == nil || !strings.Contains(err.Error(), "on another machine") {
		t.Errorf("err = %v", err)
	}
	_, _, err = Parse(data, t.TempDir(), Options{})
	if err == nil || strings.Contains(err.Error(), "on another machine") {
		t.Errorf("err = %v", err)
	}
}
