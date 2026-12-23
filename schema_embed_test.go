package main

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

// The program serves the schema it was built with, which is the file that
// "go run . -s" writes.
func TestSchemaEmbedded(t *testing.T) {
	onDisk, err := os.ReadFile("schema.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(schemaJSON, onDisk) {
		t.Error("the embedded schema is not schema.json")
	}
	var schema map[string]any
	if err := json.Unmarshal(schemaJSON, &schema); err != nil || len(schema) == 0 {
		t.Errorf("the embedded schema is not a JSON object: %v", err)
	}
}
