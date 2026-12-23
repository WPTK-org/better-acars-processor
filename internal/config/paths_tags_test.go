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

// A path setting of a language model block is read and its content sent to the
// service, or it is not: a new one is decided here. One that is sent is tagged
// readsfile:"true", so that a session cannot point it at a file of the config
// folder.
func TestLLMFilesDecided(t *testing.T) {
	notSent := map[string]string{
		"core.LLMAzure.CertificateFile":    "signs a request to the sign-in of the cloud chosen by Cloud",
		"core.LLMAzure.FederatedTokenFile": "exchanged at the sign-in of the cloud chosen by Cloud",
		"core.LLMGoogle.CredentialsFile":   "signs a request to Google's own sign-in",
	}
	seen := map[string]bool{}
	walkMembers(reflect.TypeFor[Config](), "", func(m member) {
		if !strings.HasPrefix(m.key(), "core.LLM") || m.Field.Tag.Get("path") != "true" {
			return
		}
		seen[m.key()] = true
		_, listed := notSent[m.key()]
		switch {
		case m.readsFile() && listed:
			t.Errorf("%s is tagged readsfile and listed as not sent", m.key())
		case !m.readsFile() && !listed:
			t.Errorf("%s names a file of a language model block that nobody decided: tag it readsfile:\"true\" if its content is sent to the service, or list it here with the reason", m.key())
		}
	})
	for key := range notSent {
		if !seen[key] {
			t.Errorf("%s is listed and is not a path setting", key)
		}
	}
}
