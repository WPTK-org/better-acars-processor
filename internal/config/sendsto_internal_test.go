package config

import (
	"reflect"
	"testing"
)

// An address a module says it has is where something of it is sent, whatever the
// setting is called: it is tagged so, or listed as not one with the reason.
func TestEveryReportedAddressDecided(t *testing.T) {
	c := canaryConfig()
	owners := map[uintptr]string{}
	fieldOwners(reflect.ValueOf(c), "", owners)
	tagged := map[string]bool{}
	walkMembers(reflect.TypeFor[Config](), "", func(m member) { tagged[m.key()] = m.sendsTo() })
	names := map[string]string{}
	var note func(v reflect.Value)
	note = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer:
			note(v.Elem())
		case reflect.Slice:
			for i := range v.Len() {
				note(v.Index(i))
			}
		case reflect.Struct:
			for _, m := range members(v.Type(), "") {
				note(v.FieldByIndex(m.Index))
			}
		case reflect.String:
			names[v.String()] = owners[v.Addr().Pointer()]
		}
	}
	note(reflect.ValueOf(c))
	found := 0
	for _, group := range c.moduleGroups() {
		for _, module := range group.modules {
			for _, address := range module.Info().Addresses {
				key := names[address.Value]
				if key == "" {
					t.Fatalf("%s reports the address %s, which is no setting", module.Info().Block, address.Name)
				}
				found++
				if _, listed := notDestination[key]; !tagged[key] && !listed {
					t.Errorf("%s is an address of %s: tag it sendsto:\"true\", or list it in notDestination with the reason", key, module.Info().Block)
				}
			}
		}
	}
	if found == 0 {
		t.Error("no module reports an address")
	}
}
