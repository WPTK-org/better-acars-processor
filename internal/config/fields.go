package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// fieldWarnings reports the field names in c that no message can have, which are
// otherwise silently without effect, and those that have a new name.
func fieldWarnings(c Config) (warnings []string) {
	known := map[string]bool{}
	for _, name := range annotators.KnownFields() {
		known[name] = true
	}
	newNames := map[string]string{}
	for name, old := range core.RenamedFields {
		newNames[old] = name
	}
	// A name that a setting has twice is said once.
	warn := func(where, format string, args ...any) {
		if warning := where + ": " + fmt.Sprintf(format, args...); !slices.Contains(warnings, warning) {
			warnings = append(warnings, warning)
		}
	}
	check := func(where string, names ...string) {
		for _, name := range names {
			switch {
			case newNames[name] != "":
				warn(where, "%s is now called %s: the old name works until %s", name, newNames[name], core.OldNamesUntil)
			case name != "" && !known[name] && !known[core.ListItem.ReplaceAllString(name, "")]:
				warn(where, "there is no field %q", name)
			}
		}
	}
	warnOfTower := func(where string) {
		warn(where, "%sFrom is never \"Tower\" now: write %q", core.ACARSProcessorPrefix, core.FromGroundStation)
	}
	checkModule := func(at, name string, info core.ModuleInfo) {
		for _, setting := range info.Fields {
			where := at + info.Block + "." + setting.Name
			check(where, setting.Fields...)
			if slices.ContainsFunc(setting.FromTexts, func(text string) bool { return strings.Contains(strings.ToLower(text), "tower") }) {
				warnOfTower(where)
			}
		}
		for _, tpl := range info.Templates {
			where := at + info.Block + ": " + tpl.Name
			fields, texts := core.TemplateFields(name, tpl.Value)
			check(where, fields...)
			if slices.Contains(fields, core.ACARSProcessorPrefix+"From") && slices.Contains(texts, "Tower") {
				warnOfTower(where)
			}
		}
	}
	hub := c.ACARSProcessorSettings.ACARSHub
	check("ACARSHub.ACARS.SelectedFields", hub.ACARS.SelectedFields...)
	check("ACARSHub.VDLM2.SelectedFields", hub.VDLM2.SelectedFields...)
	for i, step := range c.Steps {
		at := fmt.Sprintf("step %d: ", i+1)
		check(at+"Filter.SelectedFields", step.Filter.SelectedFields...)
		for _, m := range step.Modules() {
			checkModule(at, m.Name(), m.Info())
		}
		if unless := step.Filter.Unless; unless != nil {
			info := unless.Info()
			info.Block = "Unless"
			checkModule(at, unless.Name(), info)
		}
	}
	return warnings
}
