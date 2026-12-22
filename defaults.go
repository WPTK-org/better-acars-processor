package main

import (
	"os"

	"github.com/mattn/go-isatty"
)

// The log goes to standard error. Tests replace this.
var stderrIsTerminal = func() bool {
	return isatty.IsTerminal(os.Stderr.Fd()) || isatty.IsCygwinTerminal(os.Stderr.Fd())
}

// applyDefaults gives everything the config left unset its runtime value. It is
// the only place that does so: the `default` struct tags hold example values for
// the generated docs and are never applied to a loaded config. Nothing here may
// turn a source, filter, annotator or receiver on.
func applyDefaults(c *Config) {
	s := &c.ACARSProcessorSettings
	if s.ColorOutput == nil {
		// https://no-color.org
		terminal := stderrIsTerminal() && os.Getenv("NO_COLOR") == ""
		s.ColorOutput = &terminal
	}
	setIfUnset(&s.LogLevel, "info")
	setIfUnset(&s.LogFormat, "text")
	setIfUnset(&s.MessageQueueSize, defaultQueueSize)
	setIfUnset(&s.ACARSHub.MaxConcurrentRequests, 1)
	setIfUnset(&s.Database.Type, "sqlite")
	setIfUnset(&s.Database.SQLiteDatabasePath, "./messages.db")
	if hub := &s.ACARSHub; hub.ACARS.Host != "" {
		setIfUnset(&hub.ACARS.Port, 15550)
	}
	if hub := &s.ACARSHub; hub.VDLM2.Host != "" {
		setIfUnset(&hub.VDLM2.Port, 15555)
	}
	if d := &c.Digest; d.Schedule != "" {
		setIfUnset(&d.Time, "00:00")
		setIfUnset(&d.Weekday, "Monday")
	}
	for _, group := range c.moduleGroups() {
		for _, m := range group.modules {
			if module, ok := m.(interface{ setDefaults() }); ok {
				module.setDefaults()
			}
		}
	}
}

func setIfUnset[T comparable](value *T, fallback T) {
	var unset T
	if *value == unset {
		*value = fallback
	}
}
