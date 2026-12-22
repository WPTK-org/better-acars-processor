package main

import (
	"reflect"
	"strings"
	"testing"
)

// The embedded interfaces are not settings.
func TestEmbeddedInterfacesAreNotSettings(t *testing.T) {
	for _, v := range []any{
		ACARSConnectionConfig{}, VDLM2ConnectionConfig{}, BuiltinFilter{}, Tar1090Annotator{},
		ADSBExchangeAnnotator{}, DiscordReceiver{}, MastodonReceiver{}, NewRelicReceiver{}, WebHookReceiver{},
	} {
		typ := reflect.TypeOf(v)
		for i := range typ.NumField() {
			f := typ.Field(i)
			if f.Type.Kind() == reflect.Interface && !strings.HasPrefix(f.Tag.Get("json"), "-") {
				t.Errorf("%s.%s is read from the config", typ.Name(), f.Name)
			}
		}
	}
}
