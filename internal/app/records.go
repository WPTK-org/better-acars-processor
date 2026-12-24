package app

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// The most records kept, and the most of those that failed, are held or are
// waiting. A record of the second kind is kept after the first ring has let it go.
const (
	recentRecords    = 200
	attentionRecords = 100
)

// Record is what the page shows of one message: its head, how it ended and the
// trace of each step. The names are part of the HTTP API.
type Record struct {
	ID          string          `json:"id"`
	RunID       int             `json:"runId"`
	Seq         int64           `json:"seq"`
	At          time.Time       `json:"at"`
	ProcessedAt time.Time       `json:"processedAt"`
	Source      string          `json:"source"`
	Link        string          `json:"link"`
	Freq        *float64        `json:"freq"`
	Level       *float64        `json:"level"`
	Tail        string          `json:"tail"`
	Flight      string          `json:"flight"`
	Hex         string          `json:"hex"`
	Label       string          `json:"label"`
	Sublabel    string          `json:"sublabel"`
	BlockID     string          `json:"blockId"`
	MsgNo       string          `json:"msgNo"`
	From        string          `json:"from"`
	Station     string          `json:"station"`
	Type        string          `json:"type"`
	Operator    string          `json:"operator"`
	Text        string          `json:"text"`
	TookMs      float64         `json:"tookMs"`
	Dist        *float64        `json:"dist"`
	Outcome     core.Outcome    `json:"outcome"`
	Trace       []core.TraceRow `json:"trace"`
	// What the draft config does with the message, and whether that sends it
	// where the running config does not (newly) or no longer does (nolonger).
	// Both are left out when no preview or replay covers the message.
	Draft  *DraftSide `json:"draft,omitempty"`
	Change string     `json:"change,omitempty"`
}

// DraftSide is how a draft config handled a message, or how any config did.
type DraftSide struct {
	Outcome core.Outcome    `json:"outcome"`
	Trace   []core.TraceRow `json:"trace"`
}

// What a draft changes about a message.
const (
	ChangeSame     = "same"
	ChangeNewly    = "newly"
	ChangeNoLonger = "nolonger"
)

// sends tells whether a message goes to a receiver, or would have: it got past
// every filter. So did one that the public kill switch stopped at the receiver, or
// that the receiver left out: the helper calls no receiver and says of such a
// message that it would be sent.
func (d DraftSide) sends() bool {
	switch d.Outcome.State {
	case core.StateSent, core.StateFailed, core.StateHeld, core.StateWaiting, core.StateWouldSend:
		return true
	case core.StateFinished:
		return slices.ContainsFunc(d.Trace, func(r core.TraceRow) bool {
			return r.Kind == core.KindSend && (r.Result == core.ResultKilled || r.Result == core.ResultSkipped)
		})
	}
	return false
}

// changeOf says what the draft changes of a message, from what each side did.
func changeOf(running, draft DraftSide) string {
	switch was, is := running.sends(), draft.sends(); {
	case is && !was:
		return ChangeNewly
	case was && !is:
		return ChangeNoLonger
	}
	return ChangeSame
}

// needsAttention says whether a record is kept past the ring of recent ones.
func (r *Record) needsAttention() bool {
	switch r.Outcome.State {
	case core.StateFailed, core.StateHeld, core.StateWaiting:
		return true
	}
	return false
}

// recordOf is the record of a snapshot of a trace.
func recordOf(t *core.Trace, runID int) Record {
	h := t.Head
	return Record{
		ID: t.ID, RunID: runID, Seq: t.Seq, At: h.At.UTC(), ProcessedAt: t.ProcessedAt.UTC(),
		Source: h.Source, Link: h.Link, Freq: h.Freq, Level: h.Level,
		Tail: h.Tail, Flight: h.Flight, Hex: h.Hex, Label: h.Label, Sublabel: h.Sublabel,
		BlockID: h.BlockID, MsgNo: h.MsgNo, From: h.From, Station: h.Station,
		Type: t.Type, Operator: t.Operator, Text: h.Text, TookMs: t.TookMs, Dist: t.Dist,
		Outcome: t.Outcome(), Trace: withoutRoute(t.Rows),
	}
}

// RecordStore keeps the newest messages with their traces, in memory. It lives
// as long as the process, so it holds the records of every Run.
type RecordStore struct {
	mu                sync.Mutex
	recent, attention []*Record
	nextID            uint64
	// What the Messages header counts.
	processedTotal uint64
	hostStartedAt  time.Time
	subscribers    map[*Subscription]struct{}
	// What the current draft does with the lines of the raw-line ring, by line
	// number.
	previewSides map[int64]DraftSide
}

// SetPreview keeps what the draft did with the lines, to show with the records
// of those lines until the draft changes. nil forgets it.
func (s *RecordStore) SetPreview(sides map[int64]DraftSide) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.previewSides = sides
}

// withPreview is rec with the draft's side of it, when there is one. The lock
// is held, and the stored record is not changed.
func (s *RecordStore) withPreview(rec Record) Record {
	if side, ok := s.previewSides[rec.Seq]; ok && rec.Seq != 0 {
		rec.Draft, rec.Change = &side, changeOf(DraftSide{rec.Outcome, rec.Trace}, side)
	}
	return rec
}

// NewRecordStore makes an empty store for a host that started at startedAt.
func NewRecordStore(startedAt time.Time) *RecordStore {
	return &RecordStore{hostStartedAt: startedAt, subscribers: map[*Subscription]struct{}{}}
}

// Update adds the message of t, or changes its record, and tells the
// subscribers. It is what a trace calls when it changes.
func (s *RecordStore) Update(t *core.Trace, runID int) {
	s.mu.Lock()
	// Under the lock, so that two updates of one trace see each other's id. The
	// claim is of this copy: what is counted is what settled.
	snap, claimed := t.SnapshotClaim()
	var rec *Record
	if snap.ID == "" {
		s.nextID++
		id := fmt.Sprintf("m%d", s.nextID)
		t.SetID(id)
		snap.ID = id
		s.processedTotal++
		made := recordOf(snap, runID)
		rec = &made
		s.recent = append(s.recent, rec)
		if len(s.recent) > recentRecords {
			s.recent = slices.Delete(s.recent, 0, 1) // which clears the slot
		}
	} else if rec = s.find(snap.ID); rec != nil {
		*rec = recordOf(snap, rec.RunID)
	}
	// rec is nil when both rings let it go while it waited; it is counted all the same.
	if rec != nil {
		s.keepAttention(rec)
		out := s.withPreview(*rec)
		for sub := range s.subscribers {
			select {
			case sub.c <- out:
			default:
				// Counted, and the event stream tells its client to fetch again.
				sub.lost.Add(1)
			}
		}
	}
	s.mu.Unlock()
	if claimed {
		StepCounts.addRecord(snap)
	}
}

// keepAttention puts rec in the attention ring when it needs it, and takes it
// out when it no longer does.
func (s *RecordStore) keepAttention(rec *Record) {
	i := slices.IndexFunc(s.attention, func(r *Record) bool { return r.ID == rec.ID })
	switch {
	case rec.needsAttention() && i < 0:
		s.attention = append(s.attention, rec)
		if len(s.attention) > attentionRecords {
			s.attention = slices.Delete(s.attention, 0, 1) // which clears the slot
		}
	case !rec.needsAttention() && i >= 0:
		s.attention = slices.Delete(s.attention, i, i+1)
	}
}

// find is the record with id in either ring.
func (s *RecordStore) find(id string) *Record {
	for _, ring := range [][]*Record{s.recent, s.attention} {
		if i := slices.IndexFunc(ring, func(r *Record) bool { return r.ID == id }); i >= 0 {
			return ring[i]
		}
	}
	return nil
}

// Get is the record with id, kept in either ring.
func (s *RecordStore) Get(id string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec := s.find(id); rec != nil {
		return s.withPreview(*rec), true
	}
	return Record{}, false
}

// List is the kept records, newest first: the recent ones, then those that
// need attention and have fallen out of them.
func (s *RecordStore) List() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []Record
	for _, rec := range slices.Backward(s.recent) {
		list = append(list, s.withPreview(*rec))
	}
	for _, rec := range slices.Backward(s.attention) {
		if !slices.ContainsFunc(s.recent, func(r *Record) bool { return r.ID == rec.ID }) {
			list = append(list, s.withPreview(*rec))
		}
	}
	return list
}

// Kept is how many records there are, and how many of those need attention.
func (s *RecordStore) Kept() (kept, attention int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept = len(s.recent)
	for _, rec := range s.attention {
		if !slices.ContainsFunc(s.recent, func(r *Record) bool { return r.ID == rec.ID }) {
			kept++
		}
	}
	return kept, len(s.attention)
}

// ProcessedTotal is how many messages have been processed since the host
// started, whatever has become of their records.
func (s *RecordStore) ProcessedTotal() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.processedTotal
}

// HostStartedAt is when the process started.
func (s *RecordStore) HostStartedAt() time.Time { return s.hostStartedAt }

// Subscription is one subscriber's view of the records as they change.
type Subscription struct {
	c    chan Record
	lost atomic.Uint64
}

// C is each record as it is added or changed.
func (s *Subscription) C() <-chan Record { return s.c }

// Lost is how many updates the subscriber missed because it did not keep up,
// so that it knows to ask for the records again.
func (s *Subscription) Lost() uint64 { return s.lost.Load() }

// Subscribe returns each record as it is added or changed, and a function that
// ends the subscription. A subscriber that does not keep up misses records,
// which Lost counts.
func (s *RecordStore) Subscribe() (*Subscription, func()) {
	sub := &Subscription{c: make(chan Record, 64)}
	s.mu.Lock()
	s.subscribers[sub] = struct{}{}
	s.mu.Unlock()
	return sub, func() {
		s.mu.Lock()
		delete(s.subscribers, sub)
		s.mu.Unlock()
	}
}

// Hook is what to give a trace to call: it keeps the record of each message
// of a run.
func (s *RecordStore) Hook(runID int) func(*core.Trace) {
	return func(t *core.Trace) { s.Update(t, runID) }
}

// withoutRoute is the rows with the looked-up route taken out of what the
// annotators added, and the weather for its destination, as the receivers that
// are not private never see them either. The rows are not changed.
func withoutRoute(rows []core.TraceRow) []core.TraceRow {
	added := core.APMessage{}
	for _, row := range rows {
		for _, field := range row.Fields {
			added[field[0]] = field[1]
		}
	}
	if len(added) == 0 {
		return rows
	}
	kept := annotators.WithoutRoute(added)
	if len(kept) == len(added) {
		return rows
	}
	out := slices.Clone(rows)
	for i, row := range out {
		// A link is made from a whole field value (addedRow), so one that a
		// removed field held goes with it.
		var removed []string
		out[i].Fields = slices.DeleteFunc(slices.Clone(row.Fields), func(field [2]string) bool {
			_, ok := kept[field[0]]
			if !ok {
				removed = append(removed, field[1])
			}
			return !ok
		})
		if len(row.Links) > 0 {
			// Unless a field that is kept holds the same value.
			out[i].Links = slices.DeleteFunc(slices.Clone(row.Links), func(link string) bool {
				return slices.Contains(removed, link) && !slices.ContainsFunc(out[i].Fields, func(field [2]string) bool { return field[1] == link })
			})
		}
	}
	return out
}
