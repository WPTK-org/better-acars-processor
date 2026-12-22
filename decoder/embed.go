// Package decoder holds the Airframes decoder (MIT) as the program runs it.
// build.mjs makes the bundle.
package decoder

import _ "embed"

var (
	//go:embed prelude.js
	Prelude string
	//go:embed bundle.js
	Bundle string
)
