package core_test

import (
	"encoding/json"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// The fuzz tests run their seeds in `go test`. To search for new inputs:
// go test -fuzz FuzzDecodeACARS -fuzztime 1m
//
// Both check that no input panics while being decoded, told apart from an
// empty message the way the sources do it, and prepared.

func addSeeds(f *testing.F, kind string, extra ...string) {
	for _, path := range testutil.Samples(f, kind) {
		f.Add([]byte(testutil.ReadFile(f, path)))
	}
	for _, s := range extra {
		f.Add([]byte(s))
	}
}

func FuzzDecodeACARS(f *testing.F) {
	addSeeds(f, "acars", `null`, `[]`, `{"ack":{}}`, `{"ack":[1]}`, `{"ack":null,"tail":"..%zz /?#"}`, `{"timestamp":1e300,"freq":-1e300}`)
	f.Fuzz(func(t *testing.T, data []byte) {
		var m core.ACARSMessage
		if err := json.Unmarshal(data, &m); err != nil {
			return
		}
		_ = m == core.ACARSMessage{}
		m.Prepare()
	})
}

func FuzzDecodeVDLM2(f *testing.F) {
	addSeeds(f, "vdlm2", `null`, `[]`, `{"vdl2":null}`, `{"vdl2":{"avlc":{"acars":{"ack":{}}}}}`, `{"vdl2":{"avlc":{"acars":{"ack":[1],"reg":"..%zz /?#"}}}}`, `{"vdl2":{"freq":-1,"t":{"sec":9223372036854775807}}}`)
	f.Fuzz(func(t *testing.T, data []byte) {
		var m core.VDLM2Message
		if err := json.Unmarshal(data, &m); err != nil {
			return
		}
		_ = m == core.VDLM2Message{}
		m.Prepare()
	})
}
