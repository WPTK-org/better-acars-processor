package core

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// The working folder of the container image. Tests replace it.
var ContainerDataDir = "/data"

const DefaultConfigPath = "config.yaml"

// Exists is false only when there is certainly nothing at path.
func Exists(path string) bool {
	_, err := os.Stat(path) //nolint:gosec // the path is the operator's own setting
	return !errors.Is(err, fs.ErrNotExist)
}

// FindConfig picks the config file when -c is not given: the one in the working
// folder, or else the one beside the program, for services that start in some
// other folder.
func FindConfig(programDir string) string {
	beside := filepath.Join(programDir, DefaultConfigPath)
	if !Exists(DefaultConfigPath) && Exists(beside) {
		return beside
	}
	return DefaultConfigPath
}

// OldConfigNotice is what to tell someone whose config is still mounted where
// the container image used to read it. The image's program is in /, works in
// /data and runs as a user that cannot write /. It is "" everywhere else.
func OldConfigNotice(configPath, workDir string) string {
	if filepath.ToSlash(configPath) != "/config.yaml" || filepath.ToSlash(workDir) != ContainerDataDir {
		return ""
	}
	return "/config.yaml is where the container used to read its config. It now reads /data/config.yaml: " +
		"mount a folder that holds config.yaml and the database at /data, owned by user 10001 (see docs/UPGRADING.md)"
}

// StrandedDatabase stops a container from starting on a new, empty database
// while the one the old image used is still where it was mounted: the image
// now works in /data, so the same relative path names another file. resolved is
// the file the configured path leads to now.
func StrandedDatabase(configured, resolved, workDir string, exists func(string) bool) error {
	if filepath.ToSlash(workDir) != ContainerDataDir || filepath.IsAbs(configured) ||
		configured == ":memory:" || strings.HasPrefix(configured, "file:") || exists(resolved) {
		return nil
	}
	old := path.Join("/", filepath.ToSlash(configured))
	if !exists(old) {
		return nil
	}
	return fmt.Errorf("there is a database at %s, where the container used to keep it, and %q would now be a new, empty one: "+
		"move it, with its -wal and -shm files, into the folder mounted at /data and give it to user 10001 (see docs/UPGRADING.md)",
		old, configured)
}

// BesideConfig resolves a relative database path. A file already at the path
// from the working folder is used; a new one goes in the config file's folder.
// The container cannot write beside a config in the old place, so there a new
// one stays in the working folder.
func BesideConfig(path string) string {
	if workDir, err := os.Getwd(); err == nil && OldConfigNotice(ConfigFilePath, workDir) != "" {
		return path
	}
	// shortcut: a "file:" URI is left to SQLite, relative to the working folder.
	if path == ":memory:" || strings.HasPrefix(path, "file:") || filepath.IsAbs(path) || Exists(path) {
		return path
	}
	return filepath.Join(filepath.Dir(ConfigFilePath), path)
}
