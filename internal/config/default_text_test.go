package config

import (
	"reflect"
	"strings"
	"testing"
)

// textSettings are the addresses of every text setting in v that can be set on
// its own: those of structs, lists and pointers, in a fixed order.
func textSettings(v reflect.Value) (out []*string) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			out = textSettings(v.Elem())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				out = append(out, textSettings(v.Field(i))...)
			}
		}
	case reflect.Slice:
		for i := range v.Len() {
			out = append(out, textSettings(v.Index(i))...)
		}
	case reflect.String:
		out = append(out, v.Addr().Interface().(*string))
	}
	return out
}

// The effective view tells a default that depends on another setting by
// running ApplyDefaults again on a copy with the unnamed texts cleared. That is
// sound only while no default is the text of another setting: such a default
// would be a value the view takes for a default and shows, though it is what
// another setting holds. No default does so today; this fails when one does,
// and the value under it is then not to be shown as a default.
func TestNoDefaultCopiesAnotherSetting(t *testing.T) {
	count := len(textSettings(reflect.ValueOf(canaryConfig())))
	if count < 50 {
		t.Fatalf("only %d text settings found", count)
	}
	for i := range count {
		c := canaryConfig()
		settings := textSettings(reflect.ValueOf(c))
		*settings[i] = ""
		ApplyDefaults(c)
		if got := *settings[i]; strings.HasPrefix(got, "CANARY-") {
			t.Errorf("text setting %d is unset and ApplyDefaults gave it the text of another setting: %s", i, got)
		}
	}
}
