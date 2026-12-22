package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The working folder of the container image. Tests replace it.
var containerDataDir = "/data"

const defaultConfigPath = "config.yaml"

// exists is false only when there is certainly nothing at path.
func exists(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// findConfig picks the config file when -c is not given: the one in the working
// folder, or else the one beside the program, for services that start in some
// other folder.
func findConfig(programDir string) string {
	beside := filepath.Join(programDir, defaultConfigPath)
	if !exists(defaultConfigPath) && exists(beside) {
		return beside
	}
	return defaultConfigPath
}

// oldConfigNotice is what to tell someone whose config is still mounted where
// the container image used to read it. The image's program is in /, works in
// /data and runs as a user that cannot write /. It is "" everywhere else.
func oldConfigNotice(configPath, workDir string) string {
	if filepath.ToSlash(configPath) != "/config.yaml" || filepath.ToSlash(workDir) != containerDataDir {
		return ""
	}
	return "/config.yaml is where the container used to read its config. It now reads /data/config.yaml: " +
		"mount a folder that holds config.yaml and the database at /data, owned by user 10001 (see UPGRADING.md)"
}

// besideConfig resolves a relative database path. A file already at the path
// from the working folder is used; a new one goes in the config file's folder.
// The container cannot write beside a config in the old place, so there a new
// one stays in the working folder.
func besideConfig(path string) string {
	if workDir, err := os.Getwd(); err == nil && oldConfigNotice(configFilePath, workDir) != "" {
		return path
	}
	// shortcut: a "file:" URI is left to SQLite, relative to the working folder.
	if path == ":memory:" || strings.HasPrefix(path, "file:") || filepath.IsAbs(path) || exists(path) {
		return path
	}
	return filepath.Join(filepath.Dir(configFilePath), path)
}
