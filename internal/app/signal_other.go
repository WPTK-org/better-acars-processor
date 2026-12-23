//go:build !unix

package app

import "context"

// watchReload does nothing here: Windows has no SIGHUP, and Reload is a button.
func (h *Host) watchReload(context.Context) {}
