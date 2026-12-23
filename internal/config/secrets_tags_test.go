package config

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// canaryConfig is a config with every setting that holds text set to a value of
// its own, CANARY-001 and on, and every list and map with two entries.
func canaryConfig() *Config {
	var c Config
	n := 0
	var fill func(v reflect.Value)
	fill = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer:
			v.Set(reflect.New(v.Type().Elem()))
			fill(v.Elem())
		case reflect.Struct:
			for i := range v.NumField() {
				if v.Type().Field(i).IsExported() {
					fill(v.Field(i))
				}
			}
		case reflect.Slice:
			v.Set(reflect.MakeSlice(v.Type(), 2, 2))
			for i := range 2 {
				fill(v.Index(i))
			}
		case reflect.Map:
			v.Set(reflect.MakeMap(v.Type()))
			for i := range 2 {
				entry := reflect.New(v.Type().Elem()).Elem()
				fill(entry)
				v.SetMapIndex(reflect.ValueOf(fmt.Sprintf("key%d", i)), entry)
			}
		case reflect.String:
			n++
			v.SetString(fmt.Sprintf("CANARY-%03d", n))
		}
	}
	fill(reflect.ValueOf(&c).Elem())
	return &c
}

// fieldOwners maps the address of every text setting in v, and of every item of
// one that is a list, to the name nonSecret gives it.
func fieldOwners(v reflect.Value, where string, owners map[uintptr]string) {
	for v.Kind() == reflect.Pointer && !v.IsNil() {
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Slice:
		for i := range v.Len() {
			fieldOwners(v.Index(i), where, owners)
		}
	case reflect.Struct:
		for _, m := range members(v.Type(), typeKey(v.Type(), where)) {
			field := v.FieldByIndex(m.Index)
			switch {
			case field.Kind() == reflect.String:
				owners[field.Addr().Pointer()] = m.key()
			case field.Kind() == reflect.Slice && field.Type().Elem().Kind() == reflect.String:
				for i := range field.Len() {
					owners[field.Index(i).Addr().Pointer()] = m.key()
				}
			default:
				fieldOwners(field, m.child(), owners)
			}
		}
	}
}

func TestEveryStringFieldDecided(t *testing.T) {
	known := map[string]bool{}
	walkMembers(reflect.TypeFor[Config](), "", func(m member) {
		if !m.text() {
			return
		}
		known[m.key()] = true
		secret, path := m.Field.Tag.Get("secret") == "true", m.Field.Tag.Get("path") == "true"
		switch {
		case !m.decided():
			t.Errorf("%s holds text and is not decided: tag it secret:\"true\" or path:\"true\", or add it to nonsecret.go", m.key())
		case secret && path, (secret || path) && nonSecret[m.key()]:
			t.Errorf("%s is decided twice", m.key())
		}
	})
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for name := range nonSecret {
			if !yield(name) {
				return
			}
		}
	}) {
		if !known[name] {
			t.Errorf("nonsecret.go lists %s, which is not a text setting", name)
		}
	}
}

// What the program reads as a secret, by name, is what carries the tag.
func TestSecretTagsMatchSecrets(t *testing.T) {
	c := canaryConfig()
	owners := map[uintptr]string{}
	fieldOwners(reflect.ValueOf(c), "", owners)
	want := map[string]bool{}
	note := func(p *string) {
		name, ok := owners[reflect.ValueOf(p).Pointer()]
		if !ok {
			t.Fatalf("a secret setting points at no setting")
		}
		want[name] = true
	}
	note(&c.ACARSProcessorSettings.Database.ConnectionString)
	for _, group := range c.moduleGroups() {
		for _, m := range group.modules {
			if module, ok := m.(interface{ Secrets() []core.SecretSetting }); ok {
				for _, secret := range module.Secrets() {
					note(secret.Value)
				}
			}
		}
	}
	got := map[string]bool{}
	walkMembers(reflect.TypeFor[Config](), "", func(m member) {
		if m.Field.Tag.Get("secret") == "true" {
			got[m.key()] = true
		}
	})
	var missing, extra []string
	for name := range want {
		if !got[name] {
			missing = append(missing, name)
		}
	}
	for name := range got {
		if !want[name] {
			extra = append(extra, name)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 {
		t.Errorf("read as secrets but not tagged secret:\"true\":\n%s", strings.Join(missing, "\n"))
	}
	if len(extra) > 0 {
		t.Errorf("tagged secret:\"true\" but not read as secrets:\n%s", strings.Join(extra, "\n"))
	}
}
