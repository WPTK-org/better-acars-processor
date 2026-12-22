package core_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Without -c, a config.yaml in the working folder wins, then one beside the
// program.
func TestFindConfig(t *testing.T) {
	work, program := t.TempDir(), t.TempDir()
	t.Chdir(work)
	if got := core.FindConfig(program); got != "config.yaml" {
		t.Errorf("nothing anywhere: %q", got)
	}
	touch(t, filepath.Join(program, "config.yaml"))
	if got := core.FindConfig(program); got != filepath.Join(program, "config.yaml") {
		t.Errorf("beside the program: %q", got)
	}
	touch(t, "config.yaml")
	if got := core.FindConfig(program); got != "config.yaml" {
		t.Errorf("in the working folder: %q", got)
	}
}

// A relative database path is kept if the file is there, and otherwise starts
// at the config file's folder.
func TestBesideConfig(t *testing.T) {
	work, configDir := t.TempDir(), t.TempDir()
	t.Chdir(work)
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(configDir, "config.yaml")

	if got, want := core.BesideConfig("./messages.db"), filepath.Join(configDir, "messages.db"); got != want {
		t.Errorf("new database: %q, want %q", got, want)
	}
	for _, unchanged := range []string{":memory:", "file:x.db", filepath.Join(work, "a.db")} {
		if got := core.BesideConfig(unchanged); got != unchanged {
			t.Errorf("%q became %q", unchanged, got)
		}
	}
	touch(t, "messages.db")
	if got := core.BesideConfig("./messages.db"); got != "./messages.db" {
		t.Errorf("existing database: %q", got)
	}
}

// The image used to read /config.yaml. One still mounted there is read, with a
// warning, and a new database goes to the folder the program can write.
func TestOldContainerConfigPlace(t *testing.T) {
	for _, c := range []struct {
		config, workDir string
		warns           bool
	}{
		{"/config.yaml", "/data", true},
		{"config.yaml", "/data", false},
		{"/data/config.yaml", "/data", false},
		{"/config.yaml", "/", false},
		{"/config.yaml", "/home/someone", false},
	} {
		notice := core.OldConfigNotice(c.config, c.workDir)
		if (notice != "") != c.warns {
			t.Errorf("%s in %s: notice %q", c.config, c.workDir, notice)
		}
		if c.warns && !strings.Contains(notice, "/data/config.yaml") {
			t.Errorf("the notice does not say where to move it: %q", notice)
		}
	}
}

// A database left where the old image kept it is not passed over for a new,
// empty one.
func TestStrandedDatabase(t *testing.T) {
	for name, c := range map[string]struct {
		configured, resolved, workDir string
		files                         []string
		stops                         bool
	}{
		"old place, mounted":        {"./messages.db", "./messages.db", "/data", []string{"/messages.db"}, true},
		"config moved, still there": {"./messages.db", "/data/messages.db", "/data", []string{"/messages.db"}, true},
		"other name":                {"db/acars.db", "db/acars.db", "/data", []string{"/db/acars.db"}, true},
		"already moved":             {"./messages.db", "./messages.db", "/data", []string{"/messages.db", "./messages.db"}, false},
		"nothing left behind":       {"./messages.db", "./messages.db", "/data", nil, false},
		"asked for by full path":    {"/messages.db", "/messages.db", "/data", []string{"/messages.db"}, false},
		"in memory":                 {":memory:", ":memory:", "/data", []string{"/:memory:"}, false},
		"not the container":         {"./messages.db", "./messages.db", "/srv", []string{"/messages.db"}, false},
	} {
		err := core.StrandedDatabase(c.configured, c.resolved, c.workDir, func(path string) bool { return slices.Contains(c.files, path) })
		if (err != nil) != c.stops {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The notice is given even when the old config cannot be read, as when it
// belongs to another user.
func TestOldContainerNoticeWithUnreadableConfig(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	t.Chdir(t.TempDir())
	workDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	oldDir, oldPath := core.ContainerDataDir, core.ConfigFilePath
	t.Cleanup(func() { core.ContainerDataDir, core.ConfigFilePath = oldDir, oldPath })
	// Nothing to read at /config.yaml on a test machine.
	core.ContainerDataDir, core.ConfigFilePath = filepath.ToSlash(workDir), "/config.yaml"
	warnings, err := config.LoadConfig()
	if err == nil {
		t.Skip("this machine has a /config.yaml")
	}
	if !slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, "/data/config.yaml") }) {
		t.Errorf("warnings %q with error %v", warnings, err)
	}
}
