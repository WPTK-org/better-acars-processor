//go:build unix

package app_test

import (
	"net/http"
	"os"
	"testing"
)

// The config that replaces config.yaml has the permission bits of the file it
// replaces, not those of a file this program makes.
func TestApplyKeepsTheModeOfConfigYaml(t *testing.T) {
	a := newApplyEnv(t, applyConfig)
	if err := os.Chmod(a.path, 0o640); err != nil {
		t.Fatal(err)
	}
	a.ok(setDebug)
	wantStatus(t, a.apply(""), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("job = %v", job)
	}
	if info, err := os.Stat(a.path); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, %v", info, err)
	}
	wantStatus(t, a.post("/api/restore", "{}"), http.StatusAccepted)
	if job := a.job(); job["state"] != "done" {
		t.Fatalf("restore job = %v", job)
	}
	if info, err := os.Stat(a.path); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("mode after Restore %v, %v", info, err)
	}
}
