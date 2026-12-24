package app

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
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
	// Messages the database did not save, or whose mark it did not take at once.
	DatabaseFailures atomic.Uint64
)

// sayEvery is how often at most the log tells of something that whoever reaches a
// port can cause without end.
const sayEvery = time.Minute

// occurrences counts such things by name.
type occurrences struct {
	mu sync.Mutex
	m  map[string]*occurrence
}

type occurrence struct {
	n    uint64
	said time.Time
}

var seen occurrences

// another counts one more of name. say is set for the first one, and then once in
// sayEvery at most, when n tells how many there were.
func (o *occurrences) another(name string) (n uint64, say bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.m == nil {
		o.m = map[string]*occurrence{}
	}
	this := o.m[name]
	if this == nil {
		this = &occurrence{}
		o.m[name] = this
	}
	this.n++
	if say = this.n == 1 || time.Since(this.said) >= sayEvery; say {
		this.said = time.Now()
	}
	return this.n, say
}

func (o *occurrences) clear() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.m = nil
}

// databaseDown is when the writes to the database began to fail and when the
// latest one did, both zero while the latest one worked.
var databaseDown struct {
	sync.Mutex
	since, latest time.Time
}

// databaseWrote notes how a write of a message went.
func databaseWrote(err error) {
	databaseDown.Lock()
	defer databaseDown.Unlock()
	if err == nil {
		databaseDown.since, databaseDown.latest = time.Time{}, time.Time{}
		return
	}
	databaseDown.latest = time.Now()
	if databaseDown.since.IsZero() {
		databaseDown.since = databaseDown.latest
	}
}

// databaseFailing is how long the writes to the database have failed, as far as the
// latest one tells: one failure in a quiet night is no time at all.
func databaseFailing() time.Duration {
	databaseDown.Lock()
	defer databaseDown.Unlock()
	return databaseDown.latest.Sub(databaseDown.since)
}

// resetRunCounters starts every counter of a run over: what a Run counts is
// not kept from the one before.
func resetRunCounters() {
	for _, m := range []interface{ Clear() }{&Received.M, &FilteredBy.M, &core.SentTo.M, &core.SendFailures.M, &WouldSend.M, &DroppedMessages.M} {
		m.Clear()
	}
	sourcesMu.Lock()
	Sources.Clear()
	sourcesMu.Unlock()
	StepCounts.clear()
	seen.clear()
	Finished.Store(0)
	Panics.Store(0)
	BadLines.Store(0)
	QueueDrops.Store(0)
	DatabaseFailures.Store(0)
	databaseWrote(nil)
	core.LLMRequests.Store(0)
	core.LLMCacheHits.Store(0)
	core.LLMFailures.Store(0)
	core.LLMSkipped.Store(0)
	receivers.KilledSends.Store(0)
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
	// Listener is set for a source that waits for senders. It has no connection to
	// lose, so the connected gauge leaves it out, and health asks only for
	// Listening, which is whether it is bound now.
	Listener  bool
	Listening bool
	// When the source last delivered a line, zero if it has not.
	LastMessageAt time.Time
	// The connection in progress has delivered a line.
	delivered bool
	// An attempt to connect has ended in this run, by a failed dial or by a
	// connection that ended: until then the source is still connecting.
	tried bool
}

// word is what the status says of a source of a run that is up: listening,
// connecting (the first attempt is under way), connected or disconnected.
// listens is whether the source waits for senders.
func (s SourceState) word(listens bool) string {
	switch {
	case s.Listening:
		return "listening"
	case listens:
		return "disconnected"
	case !s.ConnectedAt.IsZero():
		return "connected"
	case !s.tried:
		return "connecting"
	}
	return "disconnected"
}

// up says whether there is a connection that counts.
func (s SourceState) up() bool {
	return s.delivered || !s.ConnectedAt.IsZero() && time.Since(s.ConnectedAt) >= StableConnection
}

// Sources holds the sourceState of each configured TCP source, by name. A
// listener source has several writers (its accept loop and one goroutine per
// connection), so updateSource changes a state under sourcesMu.
var Sources sync.Map

var sourcesMu sync.Mutex

func updateSource(name string, change func(*SourceState)) {
	sourcesMu.Lock()
	defer sourcesMu.Unlock()
	old, ok := Sources.Load(name)
	state := SourceState{Since: time.Now()}
	if ok {
		state = old.(SourceState)
	}
	before := state.word(state.Listener)
	change(&state)
	Sources.Store(name, state)
	if state.word(state.Listener) != before {
		notifySourceChange()
	}
}

// SourceAttemptEnded notes that an attempt to connect has ended, which is what
// a source that has been connecting is no longer doing.
func SourceAttemptEnded(name string) {
	updateSource(name, func(s *SourceState) { s.tried = true })
}

func SourceConnected(name string) {
	updateSource(name, func(s *SourceState) { s.ConnectedAt = time.Now() })
}

func SourceDelivered(name string) {
	updateSource(name, func(s *SourceState) { s.delivered, s.LastMessageAt = true, time.Now() })
}

// SourceListening notes that a listener is bound, and SourceNotListening that it
// is not: it is about to begin, or has stopped until it tries again.
func SourceListening(name string) {
	updateSource(name, func(s *SourceState) { s.Listener, s.Listening, s.Since = true, true, time.Now() })
}

func SourceNotListening(name string) {
	updateSource(name, func(s *SourceState) { s.Listener, s.Listening, s.Since = true, false, time.Now() })
}

func SourceDisconnected(name string) {
	updateSource(name, func(s *SourceState) {
		if s.up() {
			s.Since = time.Now()
		}
		// A connection that was made and ended is an attempt that has ended.
		s.tried = s.tried || !s.ConnectedAt.IsZero()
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
	return core.Content("since start: %d received, %d lines skipped, %d dropped at intake, %d dropped from a full queue, %d database writes failed, %d filtered, %d finished, %d sent, %d sends failed, %d in the queue",
		Received.Total(), BadLines.Load(), DroppedMessages.Total(), QueueDrops.Load(), DatabaseFailures.Load(),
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

// StepCount is what happened at one step to the messages counted so far, each
// message once. They are made from the traces, so they cannot disagree with them.
type StepCount struct {
	Reached  uint64 `json:"reached"`
	Filtered uint64 `json:"filtered"`
	Passed   uint64 `json:"passed"`
	Added    uint64 `json:"added"`
	Nothing  uint64 `json:"nothing"`
	Sent     uint64 `json:"sent"`
	Failed   uint64 `json:"failed"`
	Held     uint64 `json:"held"`
	Waiting  uint64 `json:"waiting"`
	Killed   uint64 `json:"killed"`
	// Sends tried, retries included.
	Tries uint64 `json:"tries"`
}

type stepCounts struct {
	mu sync.Mutex
	m  map[string]*StepCount
}

// StepCounts is the count of each step, by step id, since the run started.
var StepCounts stepCounts

// addRecord counts a message whose trace has settled.
func (c *stepCounts) addRecord(t *core.Trace) {
	type seen struct{ filtered, executed, added, annotated, sent, failed, held, waiting, killed, reached bool }
	steps := map[string]*seen{}
	tries := map[string]uint64{}
	var order []string
	for _, row := range t.Rows {
		s := steps[row.StepID]
		if s == nil {
			s = &seen{}
			steps[row.StepID] = s
			order = append(order, row.StepID)
		}
		// A skipped row is a module that did not run, such as an annotator in a replay.
		if row.Result == core.ResultNotReached || row.Result == core.ResultSkipped {
			continue
		}
		s.reached = true
		tries[row.StepID] += uint64(len(row.Tries))
		switch row.Kind {
		case core.KindFilter:
			s.executed = true
			s.filtered = s.filtered || row.Result == core.ResultFiltered
		case core.KindAnnotate:
			s.annotated = true
			s.added = s.added || row.Result == core.ResultAdded
		case core.KindSend:
			switch row.Result {
			case core.ResultSent:
				s.sent = true
			case core.ResultFailed:
				s.failed = true
			case core.ResultHeld:
				s.held = true
			case core.ResultWaiting:
				s.waiting = true
			case core.ResultKilled:
				s.killed = true
			}
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]*StepCount{}
	}
	for _, id := range order {
		s := steps[id]
		n := c.m[id]
		if n == nil {
			n = &StepCount{}
			c.m[id] = n
		}
		add := func(counter *uint64, when bool) {
			if when {
				*counter++
			}
		}
		add(&n.Reached, s.reached)
		add(&n.Filtered, s.filtered)
		add(&n.Passed, s.executed && !s.filtered)
		add(&n.Added, s.added)
		add(&n.Nothing, s.annotated && !s.added)
		add(&n.Sent, s.sent)
		add(&n.Failed, s.failed)
		add(&n.Held, s.held)
		add(&n.Waiting, s.waiting)
		add(&n.Killed, s.killed)
		n.Tries += tries[id]
	}
}

// Snapshot is a copy of the counts, by step id.
func (c *stepCounts) Snapshot() map[string]StepCount {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]StepCount, len(c.m))
	for id, n := range c.m {
		out[id] = *n
	}
	return out
}

func (c *stepCounts) clear() {
	c.mu.Lock()
	c.m = nil
	c.mu.Unlock()
}
