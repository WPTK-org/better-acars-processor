package config

import (
	"os"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/mattn/go-isatty"
)

// The log goes to standard error. Tests replace this.
var StderrIsTerminal = func() bool {
	return isatty.IsTerminal(os.Stderr.Fd()) || isatty.IsCygwinTerminal(os.Stderr.Fd())
}

// ApplyDefaults gives everything the config left unset its runtime value. It is
// the only place that does so: the `default` struct tags hold example values for
// the generated docs and are never applied to a loaded config. Nothing here may
// turn a source, filter, annotator or receiver on.
func ApplyDefaults(c *Config) {
	s := &c.ACARSProcessorSettings
	if s.ColorOutput == nil {
		// https://no-color.org
		terminal := StderrIsTerminal() && os.Getenv("NO_COLOR") == ""
		s.ColorOutput = &terminal
	}
	if s.PhotoLookup == nil {
		s.PhotoLookup = new(true)
	}
	core.SetIfUnset(&s.LogLevel, "info")
	core.SetIfUnset(&s.LogFormat, "text")
	core.SetIfUnset(&s.MessageQueueSize, core.DefaultQueueSize)
	core.SetIfUnset(&s.ACARSHub.MaxConcurrentRequests, 1)
	core.SetIfUnset(&s.Database.Type, "sqlite")
	core.SetIfUnset(&s.Database.SQLiteDatabasePath, "./messages.db")
	if hub := &s.ACARSHub; hub.ACARS.Host != "" {
		core.SetIfUnset(&hub.ACARS.Port, 15550)
	}
	if hub := &s.ACARSHub; hub.VDLM2.Host != "" {
		core.SetIfUnset(&hub.VDLM2.Port, 15555)
	}
	if d := &c.Digest; d.Schedule != "" {
		core.SetIfUnset(&d.Time, "00:00")
		core.SetIfUnset(&d.Weekday, "Monday")
	}
	for _, group := range c.moduleGroups() {
		for _, m := range group.modules {
			if module, ok := m.(interface{ SetDefaults() }); ok {
				module.SetDefaults()
			}
		}
	}
}
