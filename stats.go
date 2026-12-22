package main

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/sirupsen/logrus"
)

// tally is a set of atomic counters, one per key.
type tally[K comparable] struct{ m sync.Map }

func (t *tally[K]) add(key K) {
	n, _ := t.m.LoadOrStore(key, new(atomic.Uint64))
	n.(*atomic.Uint64).Add(1)
}

func (t *tally[K]) snapshot() map[K]uint64 {
	all := map[K]uint64{}
	t.m.Range(func(key, n any) bool {
		all[key.(K)] = n.(*atomic.Uint64).Load()
		return true
	})
	return all
}

func (t *tally[K]) total() (sum uint64) {
	for _, n := range t.snapshot() {
		sum += n
	}
	return sum
}

// stepModule names a module of a step, counted from 1.
type stepModule struct {
	step   int
	module string
}

// What has happened to messages since the start. Intake drops are in
// droppedMessages, queue drops in queueDrops and unreadable lines in badLines.
var (
	// Lines read into a message, by source.
	received tally[string]
	// Messages a filter stopped, and those that passed every step.
	filteredBy       tally[stepModule]
	finished, panics atomic.Uint64
	// Sends, by receiver.
	sentTo, sendFailures tally[string]
	// Sends a replay or dry run left out, by receiver.
	wouldSend tally[string]
)

// sourceState is whether a source is connected, and since when.
type sourceState struct {
	connected bool
	since     time.Time
}

// sources holds the sourceState of each configured TCP source, by name. Each
// has one writer, its reader.
var sources sync.Map

// setConnected records a source's connection. since only moves when it changes.
func setConnected(name string, connected bool) {
	if old, ok := sources.Load(name); ok && old.(sourceState).connected == connected {
		return
	}
	sources.Store(name, sourceState{connected, time.Now()})
}

func sourceStates() map[string]sourceState {
	all := map[string]sourceState{}
	sources.Range(func(name, state any) bool {
		all[name.(string)] = state.(sourceState)
		return true
	})
	return all
}

const statsEvery = 10 * time.Minute

// statsLine is the summary that is logged every statsEvery.
func statsLine(queued int) string {
	return Content("since start: %d received, %d lines skipped, %d dropped at intake, %d dropped from a full queue, %d filtered, %d finished, %d sent, %d sends failed, %d in the queue",
		received.total(), badLines.Load(), droppedMessages.total(), queueDrops.Load(),
		filteredBy.total(), finished.Load(), sentTo.total(), sendFailures.total(), queued)
}

// logStats logs the summary until ctx is cancelled.
func logStats(ctx context.Context, q *messageQueue) {
	tick := time.NewTicker(statsEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			log.Info(statsLine(q.depth()))
		}
	}
}
