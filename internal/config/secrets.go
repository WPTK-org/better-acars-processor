package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// A secret setting with this prefix names a file that holds the value.
const secretFilePrefix = "file:"

// plainLocalPath tells whether path is a relative path or a drive path, and so
// nothing that reaches another machine or a device namespace: not //host, not
// \\host, and not the \\?\, \\.\ and \??\ forms, which can name a share.
func plainLocalPath(path string) bool {
	// Not filepath.ToSlash: on Linux it leaves backslashes alone, and the same
	// config must be refused the same way on every platform.
	slashed := strings.ReplaceAll(path, `\`, "/")
	if strings.HasPrefix(slashed, "//") || strings.HasPrefix(slashed, "/??/") {
		return false
	}
	volume := filepath.VolumeName(path)
	return volume == "" || (len(volume) == 2 && volume[1] == ':')
}

// readSecretFiles replaces every secret setting of the form file:PATH with the
// trimmed contents of that file. A relative PATH starts at dir, as do the paths
// modules resolve here. Errors name the setting and never the value.
func readSecretFiles(c *Config, dir string, local bool) (errs error) {
	read := func(setting string, value *string) {
		path, ok := strings.CutPrefix(*value, secretFilePrefix)
		if !ok {
			return
		}
		if local {
			// Before any call that would reach the file: a path on another machine
			// makes Windows sign in to it.
			if !plainLocalPath(path) {
				errs = errors.Join(errs, fmt.Errorf("%s: the secret file is on another machine", setting))
				return
			}
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		contents, err := os.ReadFile(path)
		*value = strings.TrimSpace(string(contents))
		var pathError *fs.PathError
		switch {
		case errors.As(err, &pathError):
			errs = errors.Join(errs, fmt.Errorf("%s: cannot read the secret file: %w", setting, pathError.Err))
		case err != nil:
			errs = errors.Join(errs, fmt.Errorf("%s: cannot read the secret file", setting))
		case *value == "":
			errs = errors.Join(errs, fmt.Errorf("%s: the secret file is empty", setting))
		}
	}
	read("Database: ConnectionString", &c.ACARSProcessorSettings.Database.ConnectionString)
	for _, group := range c.moduleGroups() {
		for _, m := range group.modules {
			if module, ok := m.(interface{ ResolvePaths(dir string) }); ok {
				module.ResolvePaths(dir)
			}
			if module, ok := m.(interface{ Secrets() []core.SecretSetting }); ok {
				for _, secret := range module.Secrets() {
					read(fmt.Sprintf("%s: %s: %s", group.name, m.Info().Block, secret.Name), secret.Value)
				}
			}
		}
	}
	return errs
}
