//go:build unix

package app

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// watchReload makes SIGHUP a Reload, until ctx is done.
func (h *Host) watchReload(ctx context.Context) {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		defer signal.Stop(hup)
		for {
			select {
			case <-ctx.Done():
				return
			case <-hup:
				h.reloadFromSignal()
			}
		}
	}()
}
