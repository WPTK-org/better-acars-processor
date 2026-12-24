package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// QueueOptions is what a Run takes from the Host that starts it.
type QueueOptions struct {
	// Records is where the finished traces go, nil to keep none, and RunID is
	// the number of the run, which each record shows.
	Records *RecordStore
	RunID   int
	// StepIDs are the ids of the config's steps, made when the run starts. Nil
	// means s1 to sN.
	StepIDs []string
	// Lines keeps every line the sources receive, nil to keep none.
	Lines *Lines
}

// StartQueue opens the database, starts the workers and begins feeding them the
// messages left over from the last run. Nothing is queued before the workers
// run, so a backlog of any size cannot block the start. All of it stops when
// ctx is cancelled; shutdown then waits for it.
func StartQueue(ctx context.Context, opts QueueOptions) (queue *MessageQueue, err error) {
	if err := core.InitDatabase(); err != nil {
		return nil, fmt.Errorf("unable to open the database: %w", err)
	}
	// A start that fails from here on must not leave the handle open, or each
	// retry would hold another file lock or pool.
	defer func() {
		if err != nil {
			if sqlDB, dbErr := core.DB.DB(); dbErr == nil {
				_ = sqlDB.Close()
			}
		}
	}()
	if err := Migrate(); err != nil {
		return nil, fmt.Errorf("unable to migrate the database: %w", err)
	}
	q := NewMessageQueue(core.Settings.MessageQueueSize)
	q.saves = core.Settings.Database.Enabled
	// Read before the sources start, so no new message is in the list.
	if q.saves {
		refs, err := Backlog()
		if err != nil {
			return nil, fmt.Errorf("unable to read saved messages: %w", err)
		}
		q.Later(refs...)
		log.Info(core.Content("Loaded %d unprocessed messages from the db", len(refs)))
	}
	q.Stopping = ctx.Done()
	ids := opts.StepIDs
	if ids == nil {
		ids = StepIDs(len(config.Active.Steps))
	}
	p := newPipeline(config.Active.Steps, q.State, ids)
	p.Records, p.RunID = opts.Records, opts.RunID
	q.Lines = opts.Lines
	p.withLines(opts.Lines)
	p.NoSend = core.DryRun
	StartModules(q.State)
	p.Tracks = core.Settings.HTTPServer.Tracks
	StartWorkers(ctx, &q.Running, q.Messages, p.Process)
	q.Running.Go(func() { pruneLoop(ctx) })
	digest := config.Active.Digest
	q.Running.Go(func() { DigestLoop(ctx, digest, q.State, time.Now, sleepFor) })
	q.Running.Go(func() { logStats(ctx, q) })
	q.Running.Go(func() { q.Feed(ctx) })
	return q, nil
}

// LoadSavedMessages starts processing and then the sources.
func LoadSavedMessages(ctx context.Context, interactive bool, opts QueueOptions) (*MessageQueue, error) {
	q, err := StartQueue(ctx, opts)
	if err != nil {
		return nil, err
	}
	if interactive {
		SubscribeToStandardIn(q)
	} else {
		SubscribeToACARSHub(ctx, q)
	}
	return q, nil
}

// Shutdown ends the program's work, after the context given to startQueue was
// cancelled. It waits for the sources, the feeder and the workers, cancels
// what is left after grace with cancelWork, and closes the database, unless a
// save does not end.
func (q *MessageQueue) Shutdown(cancelWork context.CancelFunc, grace time.Duration) error {
	log.Info(core.Content("stopping"))
	done := make(chan struct{})
	go func() {
		// Saved unprocessed, so that the next start sends them. Before the
		// wait, which may outlast the time a stop is given.
		q.Hold.Flush()
		q.Running.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(grace):
		log.Warn(core.Attention("cancelling what is still running; unfinished messages stay unprocessed"))
		cancelWork()
		select {
		case <-done:
		case <-time.After(core.CancelGrace):
			log.Error(core.Attention("some work did not stop"))
			q.Stopped.Stuck = true
		}
	}
	q.Stopped.Delayed = q.State.CloseDropped()
	if q.Stopped.Queued = q.unsaved(); q.Stopped.Queued > 0 {
		log.Warn(core.Attention("dropped %d messages that waited for their turn: without an enabled database they cannot wait for the next start", q.Stopped.Queued))
	}
	// Standard input cannot be interrupted, so it may still hand in a line.
	// Closing the gate waits for a save in progress, which may hang.
	closed := make(chan struct{})
	go func() {
		q.gate.Lock()
		q.closed = true
		q.gate.Unlock()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(core.CancelGrace):
		return errors.New("a message is still being saved, leaving the database open")
	}
	sqlDB, err := core.DB.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}
