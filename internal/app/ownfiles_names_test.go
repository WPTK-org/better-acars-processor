package app

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// Everything the recorder makes lies under the recording folder of the config
// folder, which the own-files list holds whole.
func TestRecorderMakesFilesOnlyInTheRecordingFolder(t *testing.T) {
	folder := t.TempDir()
	h := &Host{opts: HostOptions{ConfigDir: folder}}
	r, _, err := openRecorder(h.recordingDir(), 1<<20, 1<<10)
	if err != nil {
		t.Fatal(err)
	}
	r.free = plenty
	for i := range 40 {
		r.record(int64(i+1), time.Now(), []byte(madeUp(i)))
	}
	r.annotate(1, Annotations{"x": {}})
	r.close(40)

	err = filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(folder, p)
		if rel != "." && rel != config.RecordingFolder && !strings.HasPrefix(rel, config.RecordingFolder+string(filepath.Separator)) {
			t.Errorf("the recorder made %q outside the %q folder", rel, config.RecordingFolder)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
