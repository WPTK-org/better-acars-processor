package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
)

// A secret setting with this prefix names a file that holds the value.
const secretFilePrefix = "file:"

// resolvePaths makes the relative paths of every module start at dir. It opens
// no file.
func resolvePaths(c *Config, dir string) {
	for _, group := range c.moduleGroups() {
		for _, m := range group.modules {
			if module, ok := m.(interface{ ResolvePaths(dir string) }); ok {
				module.ResolvePaths(dir)
			}
		}
	}
}

// readSecretFiles replaces every secret setting of the form file:PATH with the
// trimmed contents of that file. A relative PATH starts at dir. Errors name the setting and never the value.
func readSecretFiles(c *Config, dir string) (errs error) {
	read := func(setting string, value *string) {
		path, ok := strings.CutPrefix(*value, secretFilePrefix)
		if !ok {
			return
		}
		// What was written, not what it resolves to: a config folder on a share
		// is where the config itself came from.
		if llmauth.NetworkOrDevicePath(path) {
			*value = ""
			errs = errors.Join(errs, fmt.Errorf("%s: the secret file is on a network share or device path: use a local file", setting))
			return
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
			if module, ok := m.(interface{ Secrets() []core.SecretSetting }); ok {
				for _, secret := range module.Secrets() {
					read(fmt.Sprintf("%s: %s: %s", group.name, m.Info().Block, secret.Name), secret.Value)
				}
			}
		}
	}
	return errs
}
