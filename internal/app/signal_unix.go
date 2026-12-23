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
				// A signal and the end of the watch can be ready together, and
				// select picks one of them at random.
				if ctx.Err() == nil {
					h.reloadFromSignal()
				}
			}
		}
	}()
}
