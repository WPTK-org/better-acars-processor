package core_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestUpdateFileLeavesAnUnchangedFileAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if changed, err := core.UpdateFile(path, []byte("a")); err != nil || !changed {
		t.Fatalf("new file: changed %t, %v", changed, err)
	}
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if changed, err := core.UpdateFile(path, []byte("a")); err != nil || changed {
		t.Errorf("same contents: changed %t, %v", changed, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) {
		t.Error("an unchanged file was written")
	}
}

func TestUpdateFileReportsErrors(t *testing.T) {
	// A folder cannot be read as a file.
	if _, err := core.UpdateFile(t.TempDir(), []byte("a")); err == nil {
		t.Error("no error for a folder")
	}
}

// A wrong -c path must not run an empty config.
func TestLoadConfigMissingFile(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = filepath.Join(t.TempDir(), "nope.yaml")
	_, err := config.LoadConfig()
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("error = %v, want not found", err)
	}
}

func TestWriteAtomicPrivateAndNoSymlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	if err := core.WriteAtomic(path, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := core.WriteAtomic(path, []byte("two")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "two" {
		t.Fatalf("contents %q, %v", got, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("mode %v, want 0600", info.Mode().Perm())
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("%d files left in the folder, want only the target", len(entries))
	}

	// A link is refused, and what it points at is left alone. Windows needs a
	// privilege to make a link, so the case is skipped there; on every other
	// system a link that cannot be made fails the test, so a pass shows the
	// refusal ran.
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symbolic links are not available: %v", err)
		}
		t.Fatalf("symbolic links are not available: %v", err)
	}
	if err := core.WriteAtomic(link, []byte("x")); err == nil {
		t.Error("a symbolic link was written")
	}
	if got, _ := os.ReadFile(target); string(got) != "keep" {
		t.Errorf("the link's target was changed to %q", got)
	}
}

// A file system that cannot hold permissions must not stop the database from
// being created.
func TestCreatePrivateFileSurvivesNoPermissions(t *testing.T) {
	restore := core.SetRestrictFile(func(string) error { return core.ErrNoPermissions })
	defer restore()
	path := filepath.Join(t.TempDir(), "sub", "messages.db")
	if err := core.CreatePrivateFile(path); err != nil {
		t.Fatalf("a file system without permissions stopped the file: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("no file: %v", err)
	}
}

// Any other failure to restrict the file fails, and leaves no file behind.
func TestCreatePrivateFileFailsOtherwise(t *testing.T) {
	restore := core.SetRestrictFile(func(string) error { return errors.New("access list refused") })
	defer restore()
	path := filepath.Join(t.TempDir(), "messages.db")
	if err := core.CreatePrivateFile(path); err == nil {
		t.Fatal("a failed restriction was ignored")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file was left behind: %v", err)
	}
}

func TestMkdirPrivateMakesTheFolders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "recording")
	if err := core.MkdirPrivate(path); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		t.Fatalf("no folder: %v", err)
	}
	if err := core.MkdirPrivate(path); err != nil {
		t.Errorf("a second call failed: %v", err)
	}
}
