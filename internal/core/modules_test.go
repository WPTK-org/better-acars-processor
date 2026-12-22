package core_test

import (
	"reflect"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// A module left out of its kind's list would silently never run, and one with
// the wrong block name would be reported under it.
func TestEveryModuleIsListed(t *testing.T) {
	var step config.ProcessingStep
	listed := map[any]string{}
	for _, m := range step.Modules() {
		listed[m] = m.Info().Block
	}
	blocks := 0
	for _, kind := range []any{&step.Filter, &step.Annotate, &step.Send} {
		v := reflect.ValueOf(kind).Elem()
		for i := range v.NumField() {
			m, ok := v.Field(i).Addr().Interface().(core.Module)
			if !ok {
				continue
			}
			blocks++
			if name := v.Type().Field(i).Name; listed[m] != name {
				t.Errorf("%s.%s is listed as %q", v.Type().Name(), name, listed[m])
			}
		}
	}
	// Redact is a module that is not one of a kind.
	blocks++
	if listed[core.Module(&step.Redact)] != "Redact" {
		t.Errorf("ProcessingStep.Redact is listed as %q", listed[core.Module(&step.Redact)])
	}
	if blocks != len(listed) {
		t.Errorf("%d modules listed, the steps have %d", len(listed), blocks)
	}
}
