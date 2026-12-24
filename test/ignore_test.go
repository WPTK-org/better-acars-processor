package test_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Whoever runs the program from a clone, or follows the Compose example, has its
// files in the working tree. "git add -A" must not take the ones that hold
// secrets or messages, and must still take the repository's own.
func TestPrivateFilesAreNotCommitted(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) error {
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "core.excludesFile="}, args...)...).CombinedOutput()
		if len(out) > 0 {
			t.Logf("git %q: %s", args, out)
		}
		return err
	}
	if err := git("init", "--quiet"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(testutil.ReadFile(t, testutil.Repo(".gitignore"))), 0o600); err != nil {
		t.Fatal(err)
	}
	ignored := func(path string) bool {
		t.Helper()
		err := git("check-ignore", "--quiet", path)
		var exit *exec.ExitError
		if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
			t.Fatal(err)
		}
		return err == nil
	}
	for _, folder := range []string{"", "examples/config/"} {
		for _, name := range []string{
			"config.yaml",
			config.ConfigSibling("config.yaml", "draft"),
			config.ConfigSibling("config.yaml", "previous"),
			".config.yaml.123.tmp",
			config.AuthFileName,
			config.SetupCodeFileName,
			config.RecordingFolder + "/raw-000000000001.jsonl",
			core.SignInFile,
			"better-acars-processor.log",
			"data/better-acars-processor.log.old",
			"messages.jsonl",
		} {
			if !ignored(folder + name) {
				t.Errorf("%s would be committed", folder+name)
			}
		}
	}
	for _, path := range []string{
		"examples/config.yaml",
		"docs/demo/messages.jsonl",
		"testdata/gui/config.yaml",
		"testdata/gui/recording/raw-000000000001.jsonl",
		"internal/core/heap.go",
		"internal/app/profile.go",
	} {
		if ignored(path) {
			t.Errorf("%s would not be committed", path)
		}
	}
}

// Docker makes a missing folder for a bind mount as root, and the program cannot
// write there. So the Compose example must not let it, and the first steps must
// make each folder it mounts, fill it and give it to the container's user.
func TestFirstStepsMakeTheComposeFolders(t *testing.T) {
	stages := dockerStages(t)
	user := ""
	for _, line := range stages[len(stages)-1] {
		if name, ok := strings.CutPrefix(line, "USER "); ok {
			user = name
		}
	}
	var compose struct {
		Services map[string]struct{ Volumes []yaml.Node }
	}
	if err := yaml.Unmarshal([]byte(testutil.ReadFile(t, testutil.Repo("examples/docker-compose.yml"))), &compose); err != nil {
		t.Fatal(err)
	}
	var folders []string
	for name, service := range compose.Services {
		for _, node := range service.Volumes {
			if node.Kind == yaml.ScalarNode {
				if strings.HasPrefix(node.Value, ".") || strings.HasPrefix(node.Value, "/") {
					t.Errorf("%s: %q lets Docker make the folder: use the long form", name, node.Value)
				}
				continue
			}
			var mount struct {
				Type, Source string
				Bind         struct {
					CreateHostPath *bool `yaml:"create_host_path"`
				}
			}
			if err := node.Decode(&mount); err != nil {
				t.Fatal(err)
			}
			if mount.Type != "bind" {
				continue
			}
			if mount.Bind.CreateHostPath == nil || *mount.Bind.CreateHostPath {
				t.Errorf("%s: %s lacks create_host_path: false", name, mount.Source)
			}
			folders = append(folders, strings.TrimPrefix(mount.Source, "./"))
		}
	}
	if user == "" || len(folders) == 0 {
		t.Fatalf("user %q, folders %q", user, folders)
	}
	for _, file := range []string{"README.md", "docs/install.md", "examples/docker-compose.yml"} {
		text := testutil.ReadFile(t, testutil.Repo(file))
		for _, folder := range folders {
			for _, want := range []string{"mkdir " + folder + " && cp config.yaml " + folder + "/", "sudo chown -R " + user + " " + folder} {
				if !strings.Contains(text, want) {
					t.Errorf("%s lacks %q", file, want)
				}
			}
		}
	}
}
