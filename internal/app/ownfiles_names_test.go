package app

import (
	"path/filepath"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// The program's own files, which no path setting may name (config.ownFiles), are
// the ones the program makes. The names the config package lists are the names
// used here, so the list cannot drift from the files.
func TestOwnFileNamesAreTheOnesInUse(t *testing.T) {
	h := &Host{opts: HostOptions{ConfigDir: "folder"}}
	if got := filepath.Base(h.recordingDir()); got != config.RecordingFolder {
		t.Errorf("the recording is in %q, the list says %q", got, config.RecordingFolder)
	}
	if authFileName != config.AuthFileName || setupCodeFileName != config.SetupCodeFileName {
		t.Errorf("the login files are %q and %q", authFileName, setupCodeFileName)
	}
	if got := configSibling("config.yaml", "draft"); got != "config.draft.yaml" {
		t.Errorf("the draft is %q", got)
	}
	if !probeName.MatchString(config.ProbePrefix + "123") {
		t.Error("a probe file is not named as the list says")
	}
}
