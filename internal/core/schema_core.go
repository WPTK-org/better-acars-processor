package main

import (
	"github.com/invopop/jsonschema"
	log "github.com/sirupsen/logrus"
)

// jsonschema calls these while it reflects. Each gives SelectedFields the
// module's fields as an example.
func (ac ACARSConnectionConfig) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, ac.GetDefaultFields())
}

func (vc VDLM2ConnectionConfig) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, vc.GetDefaultFields())
}

func addFieldExamples(j *jsonschema.Schema, fields []string) {
	s, ok := j.Properties.Get("SelectedFields")
	if !ok {
		log.Fatal(Attention("a schema that takes field examples has no SelectedFields"))
	}
	s.Examples = append(s.Examples, fields)
}
