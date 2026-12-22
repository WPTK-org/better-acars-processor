package main

import (
	"github.com/invopop/jsonschema"
	log "github.com/sirupsen/logrus"
)

func (DiscordReceiver) JSONSchemaExtend(j *jsonschema.Schema) {
	fields := knownFields()
	facets, ok := j.Properties.Get("EmbedColorFacetFields")
	gradient, found := j.Properties.Get("EmbedColorGradientField")
	if !ok || !found {
		log.Fatal(Attention("the Discord schema lacks a color field"))
	}
	facets.Examples = append(facets.Examples, fields)
	for _, field := range fields {
		gradient.Examples = append(gradient.Examples, field)
	}
}
