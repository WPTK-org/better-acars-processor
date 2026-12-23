package config

import (
	"reflect"
	"strings"
	"testing"
)

// A setting that names a file on this machine is tagged path:"true", so that a
// value written through the API can be kept inside the config folder.
func TestPathTags(t *testing.T) {
	walkMembers(reflect.TypeFor[Config](), "", func(m member) {
		name := m.Field.Name
		named := name == "Path" || name == "File" || strings.HasSuffix(name, "Path") || strings.HasSuffix(name, "File") || strings.HasSuffix(name, "Dir") || strings.HasSuffix(name, "Directory") || strings.HasSuffix(name, "Folder")
		tagged := m.Field.Tag.Get("path") == "true"
		switch {
		case named && m.text() && !tagged:
			t.Errorf("%s names a file and is not tagged path:\"true\"", m.key())
		case tagged && (!m.text() || m.Field.Type.Kind() != reflect.String):
			t.Errorf("%s is tagged path:\"true\" and is not a text setting", m.key())
		}
	})
}
