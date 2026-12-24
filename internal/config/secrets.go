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

// eachSecret calls visit with every secret setting of c that can hold a file:
// value, with its name for the check lines.
func eachSecret(c *Config, visit func(setting string, value *string)) {
	visit("Database: ConnectionString", &c.ACARSProcessorSettings.Database.ConnectionString)
	for _, group := range c.moduleGroups() {
		for _, m := range group.modules {
			if module, ok := m.(interface{ Secrets() []core.SecretSetting }); ok {
				for _, secret := range module.Secrets() {
					visit(fmt.Sprintf("%s: %s: %s", group.name, m.Info().Block, secret.Name), secret.Value)
				}
			}
		}
	}
}

// refuseOwnSecretFiles is an error line for every secret setting of c that is
// read from one of the program's own files, such as file:auth.json, whose content
// would go to the destination of the setting. With blank the value is emptied, so
// that the file is not read. dir is the config folder, which a relative name
// starts at, and own as for checkOwnFiles.
func refuseOwnSecretFiles(c *Config, dir string, blank bool, own *ownFiles) (errs []error) {
	eachSecret(c, func(setting string, value *string) {
		path, ok := strings.CutPrefix(*value, secretFilePrefix)
		if !ok || path == "" {
			return
		}
		if own == nil {
			o := ownFilesOf(dir)
			own = &o
		}
		if own.names(dir, path) {
			errs = append(errs, fmt.Errorf("%s: %s", setting, OwnFileMessage))
			if blank {
				*value = ""
			}
		}
	})
	return errs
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
		// Some Windows programs write a byte order mark in front.
		*value = strings.TrimSpace(strings.TrimPrefix(string(contents), "\ufeff"))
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
	eachSecret(c, read)
	return errs
}
