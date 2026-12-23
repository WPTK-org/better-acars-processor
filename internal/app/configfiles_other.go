//go:build !unix

package app

// deviceOf has no answer here: a file that is mounted alone is a Unix matter.
var deviceOf = func(string) (uint64, bool) { return 0, false }
