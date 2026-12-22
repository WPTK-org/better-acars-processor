package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// A secret setting with this prefix names a file that holds the value.
const secretFilePrefix = "file:"

// secretSetting is a module setting that may name a file. A module with any
// lists them in a secrets method.
type secretSetting struct {
	name  string
	value *string
}

// readSecretFiles replaces every secret setting of the form file:PATH with the
// trimmed contents of that file. A relative PATH starts at dir. Errors name the
// setting and never the value.
func readSecretFiles(c *Config, dir string) (errs error) {
	read := func(setting string, value *string) {
		path, ok := strings.CutPrefix(*value, secretFilePrefix)
		if !ok {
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
			if module, ok := m.(interface{ secrets() []secretSetting }); ok {
				for _, secret := range module.secrets() {
					read(fmt.Sprintf("%s: %s: %s", group.name, m.info().block, secret.name), secret.value)
				}
			}
		}
	}
	return errs
}
