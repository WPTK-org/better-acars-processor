package main

import (
	"encoding/json"
	"testing"
)

// The fuzz tests run their seeds in `go test`. To search for new inputs:
// go test -fuzz FuzzDecodeACARS -fuzztime 1m
//
// Both check that no input panics while being decoded, told apart from an
// empty message the way the sources do it, and prepared.

func addSeeds(f *testing.F, kind string, extra ...string) {
	for _, path := range samples(f, kind) {
		f.Add([]byte(readFile(f, path)))
	}
	for _, s := range extra {
		f.Add([]byte(s))
	}
}

func FuzzDecodeACARS(f *testing.F) {
	addSeeds(f, "acars", `null`, `[]`, `{"ack":{}}`, `{"ack":[1]}`, `{"ack":null,"tail":"..%zz /?#"}`, `{"timestamp":1e300,"freq":-1e300}`)
	f.Fuzz(func(t *testing.T, data []byte) {
		var m ACARSMessage
		if err := json.Unmarshal(data, &m); err != nil {
			return
		}
		_ = m == ACARSMessage{}
		m.Prepare()
	})
}

func FuzzDecodeVDLM2(f *testing.F) {
	addSeeds(f, "vdlm2", `null`, `[]`, `{"vdl2":null}`, `{"vdl2":{"avlc":{"acars":{"ack":{}}}}}`, `{"vdl2":{"avlc":{"acars":{"ack":[1],"reg":"..%zz /?#"}}}}`, `{"vdl2":{"freq":-1,"t":{"sec":9223372036854775807}}}`)
	f.Fuzz(func(t *testing.T, data []byte) {
		var m VDLM2Message
		if err := json.Unmarshal(data, &m); err != nil {
			return
		}
		_ = m == VDLM2Message{}
		m.Prepare()
	})
}
