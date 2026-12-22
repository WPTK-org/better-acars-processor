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
	for i := range c.Steps {
		step := &c.Steps[i]
		at := func(name string) string { return fmt.Sprintf("step %d: %s", i+1, name) }
		read(at("Tar1090: URL"), &step.Annotate.Tar1090.URL)
		read(at("ADSB: APIKey"), &step.Annotate.ADSB.APIKey)
		read(at("Discord: URL"), &step.Send.Discord.URL)
		read(at("Mastodon: ClientID"), &step.Send.Mastodon.ClientID)
		read(at("Mastodon: ClientSecret"), &step.Send.Mastodon.ClientSecret)
		read(at("Mastodon: AccessToken"), &step.Send.Mastodon.AccessToken)
		read(at("NewRelic: APIKey"), &step.Send.NewRelic.APIKey)
		read(at("Webhook: URL"), &step.Send.Webhook.URL)
		for j := range step.Send.Webhook.Headers {
			read(at(fmt.Sprintf("Webhook: Headers[%d].Value", j)), &step.Send.Webhook.Headers[j].Value)
		}
	}
	return errs
}
