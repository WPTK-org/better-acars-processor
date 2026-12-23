// Package web holds the pages and files of the web interface, embedded in the
// program so that one binary serves them. There is no build step: the scripts
// are plain ES modules and the styles plain CSS.
package web

import "embed"

// Files holds pages/ (the HTML of each page) and assets/ (styles, scripts,
// fonts, icons and the words of the interface). Names that start with "." or
// "_" are left out by go:embed, which is what we want.
//
//go:embed pages assets
var Files embed.FS
