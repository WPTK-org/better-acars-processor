//go:build !windows

package main

import "context"

// runAsService runs serve under the Windows service manager. There is none
// here, so the program was not started by it.
func runAsService(func(context.Context) int) (code int, isService bool) {
	return 0, false
}
