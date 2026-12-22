package main

import (
	"fmt"
)

// unknownFieldWarnings reports the field names in c that no message can have,
// which are otherwise silently without effect.
func unknownFieldWarnings(c Config) (warnings []string) {
	known := map[string]bool{}
	for _, name := range knownFields() {
		known[name] = true
	}
	for name, old := range renamedFields {
		known[old] = known[name]
	}
	check := func(where string, names ...string) {
		for _, name := range names {
			if name != "" && !known[name] && !known[listItem.ReplaceAllString(name, "")] {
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
		for _, m := range step.modules() {
			info := m.info()
			for _, setting := range info.fields {
				check(at+info.block+"."+setting.name, setting.fields...)
			}
			for _, tpl := range info.templates {
				check(at+info.block+": "+tpl.name, templateFields(m.Name(), tpl.value)...)
			}
		}
	}
	return warnings
}
