package config

import (
	"fmt"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// unknownFieldWarnings reports the field names in c that no message can have,
// which are otherwise silently without effect.
func unknownFieldWarnings(c Config) (warnings []string) {
	known := map[string]bool{}
	for _, name := range annotators.KnownFields() {
		known[name] = true
	}
	for name, old := range core.RenamedFields {
		known[old] = known[name]
	}
	check := func(where string, names ...string) {
		for _, name := range names {
			if name != "" && !known[name] && !known[core.ListItem.ReplaceAllString(name, "")] {
				warnings = append(warnings, fmt.Sprintf("%s: there is no field %q", where, name))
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
			info := m.Info()
			for _, setting := range info.Fields {
				check(at+info.Block+"."+setting.Name, setting.Fields...)
			}
			for _, tpl := range info.Templates {
				check(at+info.Block+": "+tpl.Name, core.TemplateFields(m.Name(), tpl.Value)...)
			}
		}
	}
	return warnings
}
