package app

import (
	"context"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// Runner is one run of the pipeline: the database, the queue, the workers, the
// sources and the loops that go with them. It lives from one Start to the Stop
// that ends it, and the Host's web server outlives it. A config is applied by
// stopping the Runner and starting another.
type Runner struct {
	// Feed is what the run published; the Host's routes read it.
	Feed *MessageFeed
	// Depth is how many messages wait for a worker. Nil means none.
	Depth func() int
	// Tracks is whether this run keeps positions and serves them. It is read
	// when the run starts, so the routes never read the settings that Apply
	// replaces.
	Tracks bool
	// Queue is where the run's sources put what they receive.
	Queue *MessageQueue

	stop       context.CancelFunc
	cancelWork context.CancelFunc
	// Closed by Stop, which ends the requests that stream from this run.
	ended chan struct{}
}

// startRunner starts the pipeline of the config that is committed, until
// parent is done or Stop is called. core.ShutdownContext is new for each run,
// and a start that fails puts back the one it found. shortcut: the variable is
// read without a lock all over the program; Host.Start and Stop are serialised
// and a Stop waits for the run's work, so only work that ignored its stop could
// race with the next write. Make it an accessor when a caller needs it earlier.
func startRunner(parent context.Context, interactive bool) (*Runner, error) {
	ctx, stop := context.WithCancel(parent)
	// Cancelled later, for work that does not finish in time.
	work, cancelWork := context.WithCancel(context.Background())
	previous := core.ShutdownContext
	core.ShutdownContext = work
	q, err := LoadSavedMessages(ctx, interactive)
	if err != nil {
		stop()
		cancelWork()
		core.ShutdownContext = previous
		return nil, err
	}
	return &Runner{
		Feed:       q.Events,
		Depth:      q.depth,
		Tracks:     core.Settings.HTTPServer.Tracks,
		Queue:      q,
		stop:       stop,
		cancelWork: cancelWork,
		ended:      make(chan struct{}),
	}, nil
}

// Stop ends the run: the sources stop, work in flight gets core.ShutdownGrace
// to finish, and the database is closed. It returns when all of it has.
func (r *Runner) Stop() {
	r.stop()
	if err := r.Queue.Shutdown(r.cancelWork, core.ShutdownGrace); err != nil {
		log.Error(core.Attention("unable to close the database: %v", err))
	}
	r.cancelWork()
	close(r.ended)
}
