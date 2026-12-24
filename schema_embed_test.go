package main

import (
	"encoding/json"
	"testing"
)

// The program serves the schema it was built with. That it is the one of the code
// is checked by "go run . -s -check".
func TestSchemaEmbedded(t *testing.T) {
	var schema map[string]any
	if err := json.Unmarshal(schemaJSON, &schema); err != nil || len(schema) == 0 {
		t.Errorf("the embedded schema is not a JSON object: %v", err)
	}
}
