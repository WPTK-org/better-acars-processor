package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	log "github.com/sirupsen/logrus"
)

// startQueue opens the database, starts the workers and begins feeding them the
// messages left over from the last run. Nothing is queued before the workers
// run, so a backlog of any size cannot block the start. All of it stops when
// ctx is cancelled; shutdown then waits for it.
func startQueue(ctx context.Context) (*messageQueue, error) {
	if err := InitDatabase(); err != nil {
		return nil, fmt.Errorf("unable to open the database: %w", err)
	}
	if err := migrate(); err != nil {
		return nil, fmt.Errorf("unable to migrate the database: %w", err)
	}
	q := newMessageQueue(Settings.MessageQueueSize)
	// Read before the sources start, so no new message is in the list.
	if Settings.Database.Enabled {
		refs, err := backlog()
		if err != nil {
			return nil, fmt.Errorf("unable to read saved messages: %w", err)
		}
		q.later(refs...)
		log.Info(Content("Loaded %d unprocessed messages from the db", len(refs)))
	}
	q.stopping = ctx.Done()
	p := newPipeline(config.Steps, q.state)
	p.noSend = dryRun
	startModules(q.state)
	feed, err := startHTTP(ctx, q)
	if err != nil {
		return nil, err
	}
	p.feed = feed
	p.tracks = Settings.HTTPServer.Tracks
	startWorkers(ctx, &q.running, q.messages, p.process)
	q.running.Go(func() { pruneLoop(ctx) })
	q.running.Go(func() { digestLoop(ctx, q.state, time.Now, sleepFor) })
	q.running.Go(func() { logStats(ctx, q) })
	q.running.Go(func() { q.feed(ctx) })
	return q, nil
}

// LoadSavedMessages starts processing and then the sources.
func LoadSavedMessages(ctx context.Context, interactive bool) (*messageQueue, error) {
	q, err := startQueue(ctx)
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

// How long a stop waits for work in flight, and then for it to end once it has
// been cancelled.
const (
	shutdownGrace = 10 * time.Second
	cancelGrace   = 3 * time.Second
)

// shutdown ends the program's work, after the context given to startQueue was
// cancelled. It waits for the sources, the feeder and the workers, cancels
// what is left after grace with cancelWork, and closes the database, unless a
// save does not end.
func (q *messageQueue) shutdown(cancelWork context.CancelFunc, grace time.Duration) error {
	log.Info(Content("stopping"))
	done := make(chan struct{})
	go func() {
		// Saved unprocessed, so that the next start sends them. Before the
		// wait, which may outlast the time a stop is given.
		if held := q.hold.flush(); held > 0 && !Settings.Database.Enabled {
			log.Warn(Attention("lost %d held messages: without an enabled database they cannot wait for the next start", held))
		}
		q.running.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(grace):
		log.Warn(Attention("cancelling what is still running; unfinished messages stay unprocessed"))
		cancelWork()
		select {
		case <-done:
		case <-time.After(cancelGrace):
			log.Error(Attention("some work did not stop"))
		}
	}
	q.state.close()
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
	case <-time.After(cancelGrace):
		return errors.New("a message is still being saved, leaving the database open")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}
