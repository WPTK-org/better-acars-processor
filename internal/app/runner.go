package app

import (
	"context"
	"strconv"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

// Runner is one run of the pipeline: the database, the queue, the workers, the
// sources and the loops that go with them. It lives from one Start to the Stop
// that ends it, and the Host's web server outlives it. A config is applied by
// stopping the Runner and starting another.
type Runner struct {
	// ID numbers the runs of a Host from 1, and StartedAt is when this one began.
	ID        int
	StartedAt time.Time
	// StepIDs and Shapes describe the steps of the config the run started with.
	StepIDs []string
	Shapes  []StepShape
	// Depth is how many messages wait for a worker. Nil means none.
	Depth func() int
	// Tracks is whether this run keeps positions and serves them. It is read
	// when the run starts, so the routes never read the settings that Apply
	// replaces.
	Tracks bool
	// DB is the run's database, for the routes: core.DB is the next run's as soon
	// as that one starts.
	DB *gorm.DB
	// Queue is where the run's sources put what they receive.
	Queue *MessageQueue

	stop       context.CancelFunc
	cancelWork context.CancelFunc
	// Takes this run's shutdown context back, which Stop does last.
	restore func()
	// Closed by Stop, which ends the requests that stream from this run.
	ended chan struct{}
}

// Stopped is what the stop of a run lost, and whether it ended in time.
type Stopped struct {
	// Delayed is how many sends that waited out a delay were dropped, and Queued
	// how many messages that waited for a worker.
	Delayed, Queued int
	// Stuck is that some work did not end. It ends with the step it is in.
	Stuck bool
}

// lines say so to the person who asked for the stop.
func (s Stopped) lines() []string {
	lines := []string{}
	dropped := func(n int, one, many string) {
		switch n {
		case 0:
		case 1:
			lines = append(lines, "1 "+one+" was dropped.")
		default:
			lines = append(lines, strconv.Itoa(n)+" "+many+" were dropped.")
		}
	}
	dropped(s.Delayed, "waiting send", "waiting sends")
	dropped(s.Queued, "queued message", "queued messages")
	if s.Stuck {
		lines = append(lines, "Some work of the run before did not stop in time. It ends with the step it is in.")
	}
	return lines
}

// StepShape says what a step does, and so which counts apply to it.
type StepShape struct{ Filters, Annotates, Sends bool }

// shapesOf is the shape of each step of a config.
func shapesOf(steps []config.ProcessingStep) []StepShape {
	shapes := make([]StepShape, len(steps))
	for i, s := range steps {
		k := config.StepKinds(s)
		shapes[i] = StepShape{k.Filters, k.Annotates, k.Sends}
	}
	return shapes
}

// startRunner starts the pipeline of the config that is committed, until
// parent is done or Stop is called. core.Shutdown is new for each run, and a
// start that fails puts back the one it found. The records of its messages go to
// records, as run number id, and the lines it receives go to lines.
func startRunner(parent context.Context, interactive bool, records *RecordStore, lines *Lines, id int) (*Runner, error) {
	ctx, stop := context.WithCancel(parent)
	// Cancelled later, for work that does not finish in time.
	work, cancelWork := context.WithCancel(context.Background())
	restore := core.SetShutdown(work)
	// Made here, once, so that the pipeline, the records and the counts of the
	// run all name a step the same way.
	ids := StepIDs(len(config.Active.Steps))
	q, err := LoadSavedMessages(ctx, interactive, QueueOptions{Records: records, RunID: id, StepIDs: ids, Lines: lines})
	if err != nil {
		stop()
		cancelWork()
		restore()
		return nil, err
	}
	return &Runner{
		ID:         id,
		StartedAt:  time.Now(),
		StepIDs:    ids,
		Shapes:     shapesOf(config.Active.Steps),
		Depth:      q.depth,
		Tracks:     core.Settings.HTTPServer.Tracks,
		DB:         core.DB,
		Queue:      q,
		stop:       stop,
		cancelWork: cancelWork,
		restore:    restore,
		ended:      make(chan struct{}),
	}, nil
}

// Stop ends the run: the sources stop, work in flight gets core.ShutdownGrace
// to finish, and the database is closed. It returns when all of it has, or when
// what is left does not end.
func (r *Runner) Stop() Stopped {
	r.stop()
	if err := r.Queue.Shutdown(r.cancelWork, core.ShutdownGrace); err != nil {
		log.Error(core.Attention("unable to close the database: %v", err))
	}
	r.cancelWork()
	// Last, on purpose: until now core.Shutdown() was this run's context, which
	// the line above cancelled. After it, between runs, Shutdown() is a live
	// context again, so work that outlives its run (a send or a lookup made while
	// no run is up) is not cut short by a stop signal that was meant for the run
	// before; it ends at its own timeout. The next start makes its own.
	r.restore()
	close(r.ended)
	return r.Queue.Stopped
}
