package main

import _ "embed"

// schemaJSON is the JSON schema of the config file, which "go run . -s" makes and
// the program serves at /api/schema.
//
//go:embed schema.json
var schemaJSON []byte
