package config

import "reflect"

// CanaryConfig is a config with every text setting set to a value of its own.
func CanaryConfig() *Config { return canaryConfig() }

// SecretCanaries are the values of the settings in c that are secret.
func SecretCanaries(c *Config) (values []string) {
	owners := map[uintptr]string{}
	fieldOwners(reflect.ValueOf(c), "", owners)
	secret := map[string]bool{}
	walkMembers(reflect.TypeFor[Config](), "", func(m member) { secret[m.key()] = m.secret() })
	var visit func(v reflect.Value)
	visit = func(v reflect.Value) {
		for v.Kind() == reflect.Pointer && !v.IsNil() {
			v = v.Elem()
		}
		switch v.Kind() {
		case reflect.Slice:
			for i := range v.Len() {
				visit(v.Index(i))
			}
		case reflect.Struct:
			for _, m := range members(v.Type(), "") {
				visit(v.FieldByIndex(m.Index))
			}
		case reflect.String:
			if name, ok := owners[v.Addr().Pointer()]; ok && secret[name] {
				values = append(values, v.String())
			}
		}
	}
	visit(reflect.ValueOf(c))
	return values
}

// EffectiveOf is the effective view of a config that is already loaded.
func EffectiveOf(c Config) any {
	return effectiveOf(reflect.ValueOf(c), reflect.Value{}, nil, "", false, false, false, false)
}

// ViewLoaded is the config the effective view is built from, read by exactly
// the parse that view uses.
func ViewLoaded(data []byte, dir string) Loaded {
	loaded, _, _ := viewParse(data, dir, nil)
	return loaded
}

// NotDestination is the text settings that are named like a destination and are not one.
var NotDestination = notDestination

// WalkTextSettings calls visit for every text setting: its key, its name and
// whether it is tagged sendsto.
func WalkTextSettings(visit func(key, name string, sendsTo bool)) {
	walkMembers(reflect.TypeFor[Config](), "", func(m member) {
		if m.text() {
			visit(m.key(), m.Field.Name, m.sendsTo())
		}
	})
}
