package main

import (
	"reflect"
	"testing"
)

// A module left out of its kind's list would silently never run, and one with
// the wrong block name would be reported under it.
func TestEveryModuleIsListed(t *testing.T) {
	var step ProcessingStep
	listed := map[any]string{}
	for _, m := range step.modules() {
		listed[m] = m.info().block
	}
	blocks := 0
	for _, kind := range []any{&step.Filter, &step.Annotate, &step.Send} {
		v := reflect.ValueOf(kind).Elem()
		for i := range v.NumField() {
			m, ok := v.Field(i).Addr().Interface().(Module)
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
	if listed[Module(&step.Redact)] != "Redact" {
		t.Errorf("ProcessingStep.Redact is listed as %q", listed[Module(&step.Redact)])
	}
	if blocks != len(listed) {
		t.Errorf("%d modules listed, the steps have %d", len(listed), blocks)
	}
}
