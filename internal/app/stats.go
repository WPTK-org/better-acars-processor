package app

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// StepModule names a module of a step, counted from 1.
type StepModule struct {
	Step   int
	Module string
}

// What has happened to messages since the start. Intake drops are in
// droppedMessages, queue drops in queueDrops and unreadable lines in badLines.
var (
	// Lines read into a message, by source.
	Received core.Tally[string]
	// Messages a filter stopped, and those that passed every step.
	FilteredBy       core.Tally[StepModule]
	Finished, Panics atomic.Uint64
	// Sends a replay or dry run left out, by receiver.
	WouldSend core.Tally[string]
)

// resetRunCounters starts every counter of a run over: what a Run counts is
// not kept from the one before.
func resetRunCounters() {
	for _, m := range []interface{ Clear() }{&Received.M, &FilteredBy.M, &core.SentTo.M, &core.SendFailures.M, &WouldSend.M, &DroppedMessages.M} {
		m.Clear()
	}
	Sources.Clear()
	Finished.Store(0)
	Panics.Store(0)
	BadLines.Store(0)
	QueueDrops.Store(0)
	core.LLMRequests.Store(0)
	core.LLMCacheHits.Store(0)
	core.LLMFailures.Store(0)
	core.LLMSkipped.Store(0)
}

// ResetRunCounters is resetRunCounters for the packages that test this one.
func ResetRunCounters() { resetRunCounters() }

// How long a connection that delivers nothing must stay up to count: a port
// proxy with nothing behind it accepts and closes at once.
const StableConnection = time.Minute

// SourceState is a source's connection.
type SourceState struct {
	// When the last connection that counted ended, or the start.
	Since time.Time
	// When the connection in progress was made, zero without one.
	ConnectedAt time.Time
	// The connection in progress has delivered a line.
	delivered bool
}

// up says whether there is a connection that counts.
func (s SourceState) up() bool {
	return s.delivered || !s.ConnectedAt.IsZero() && time.Since(s.ConnectedAt) >= StableConnection
}

// Sources holds the sourceState of each configured TCP source, by name. Each
// has one writer, its reader.
var Sources sync.Map

func updateSource(name string, change func(*SourceState)) {
	old, ok := Sources.Load(name)
	state := SourceState{Since: time.Now()}
	if ok {
		state = old.(SourceState)
	}
	change(&state)
	Sources.Store(name, state)
}

func SourceConnected(name string) {
	updateSource(name, func(s *SourceState) { s.ConnectedAt = time.Now() })
}

func SourceDelivered(name string) {
	updateSource(name, func(s *SourceState) { s.delivered = true })
}

func SourceDisconnected(name string) {
	updateSource(name, func(s *SourceState) {
		if s.up() {
			s.Since = time.Now()
		}
		s.ConnectedAt, s.delivered = time.Time{}, false
	})
}

func sourceStates() map[string]SourceState {
	all := map[string]SourceState{}
	Sources.Range(func(name, state any) bool {
		all[name.(string)] = state.(SourceState)
		return true
	})
	return all
}

const statsEvery = 10 * time.Minute

// StatsLine is the summary that is logged every statsEvery.
func StatsLine(queued int) string {
	return core.Content("since start: %d received, %d lines skipped, %d dropped at intake, %d dropped from a full queue, %d filtered, %d finished, %d sent, %d sends failed, %d in the queue",
		Received.Total(), BadLines.Load(), DroppedMessages.Total(), QueueDrops.Load(),
		FilteredBy.Total(), Finished.Load(), core.SentTo.Total(), core.SendFailures.Total(), queued) + core.LLMStats()
}

// logStats logs the summary until ctx is cancelled.
func logStats(ctx context.Context, q *MessageQueue) {
	tick := time.NewTicker(statsEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			log.Info(StatsLine(q.depth()))
		}
	}
}
