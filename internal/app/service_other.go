//go:build !windows

package app

import "context"

// runAsService runs serve under the Windows service manager. There is none
// here, so the program was not started by it.
func RunAsService(func(context.Context) int) (code int, isService bool) {
	return 0, false
}
