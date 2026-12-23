package app

import (
	"context"
	"os"
	"path/filepath"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sys/windows/svc"
)

// The name is only used when a process holds several services, which this one
// does not, so the service can be installed under any name.
const serviceName = "better-acars-processor"

// The log file of a service that was not given one, beside the config file.
const serviceLogName = serviceName + ".log"

// How long the service manager is told a stop can take. Shutdown gives work in
// flight shutdownGrace and then closes the database.
const serviceStopWait = 12 * core.ShutdownGrace

// RunAsService runs serve under the Windows service manager, if that is what
// started the program. A stop from the manager cancels serve's context.
func RunAsService(serve func(context.Context) int) (code int, isService bool) {
	if in, err := svc.IsWindowsService(); err != nil || !in {
		return 0, false
	}
	// A service starts in System32 and has no terminal: work in the program's
	// folder, and log to a file.
	if program, err := os.Executable(); err == nil {
		if err := os.Chdir(filepath.Dir(program)); err != nil {
			log.Error(core.Attention("unable to use the program's folder: %v", err))
		}
	}
	if LogFilePath == "" {
		LogFilePath = filepath.Join(filepath.Dir(core.ConfigFilePath), serviceLogName)
	}
	h := &serviceHandler{serve: serve}
	if err := svc.Run(serviceName, h); err != nil {
		log.Error(core.Attention("unable to run as a service: %v", err))
		return 1, true
	}
	return h.code, true
}

type serviceHandler struct {
	serve func(context.Context) int
	// What serve returned.
	code int
}

// Execute runs serve and answers the service manager until it returns. A code
// other than 0 is reported as the service's own exit code.
func (h *serviceHandler) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- h.serve(ctx) }()
	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	status <- running
	for {
		select {
		case h.code = <-done:
			return h.code != 0, uint32(h.code) //nolint:gosec // an exit code, never negative
		case request := <-requests:
			switch request.Cmd {
			case svc.Interrogate:
				status <- request.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: uint32(serviceStopWait.Milliseconds())} //nolint:gosec // two minutes
				cancel()
				h.code = <-done
				return h.code != 0, uint32(h.code) //nolint:gosec // as above
			}
		}
	}
}
