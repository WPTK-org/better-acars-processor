package core

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// The words a trace uses. They are part of the HTTP API.
const (
	// Row kinds.
	KindFilter   = "filter"
	KindAnnotate = "annotate"
	KindRedact   = "redact"
	KindSend     = "send"

	// Results of a filter row.
	ResultPassed   = "passed"
	ResultFiltered = "filtered"
	// Results of an annotate row; "skipped" is also a filter row's flag, and the
	// result of a send row whose receiver left the message out.
	ResultAdded   = "added"
	ResultNothing = "nothing"
	ResultSkipped = "skipped"
	ResultApplied = "applied"
	// Results of a send row.
	ResultSent      = "sent"
	ResultFailed    = "failed"
	ResultHeld      = "held"
	ResultWaiting   = "waiting"
	ResultKilled    = "killed"
	ResultRefused   = "refused"
	ResultWouldSend = "wouldsend"
	// Every kind: the message stopped before the row's turn.
	ResultNotReached = "notreached"

	// States of a message.
	StateSent      = "sent"
	StateFiltered  = "filtered"
	StateFailed    = "failed"
	StateHeld      = "held"
	StateWaiting   = "waiting"
	StateFinished  = "finished"
	StateWouldSend = "wouldsend"
)

// RemoteTextLimit is the most characters of text that came from another
// service that a trace keeps.
const RemoteTextLimit = 200

// CleanRemoteText makes text from a remote service safe to show: control and
// format characters removed (bidirectional controls and zero-width characters
// among them; a line break becomes a space), cut to RemoteTextLimit characters.
func CleanRemoteText(s string) string { return cleanRemote(s, RemoteTextLimit) }

// RemoteLinkLimit is the longest address a trace keeps as a link.
const RemoteLinkLimit = 2048

// CleanRemoteLink is a web address from a remote service as CleanRemoteText
// makes it safe, but not cut short, which would break it. ok is false when it
// is longer than RemoteLinkLimit.
func CleanRemoteLink(s string) (link string, ok bool) {
	if len(s) > 4*RemoteLinkLimit {
		return "", false
	}
	link = cleanRemote(s, RemoteLinkLimit+1)
	return link, len([]rune(link)) <= RemoteLinkLimit
}

func cleanRemote(s string, limit int) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == '\t' || r == '\u0085' || r == '\u2028' || r == '\u2029':
			r = ' '
		// Joiners are part of how some scripts and emoji are written.
		case r == '\u200c' || r == '\u200d':
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			continue
		}
		if n == limit {
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// Try is one attempt to send.
type Try struct {
	At     time.Time `json:"at"`
	Ms     float64   `json:"ms"`
	OK     bool      `json:"ok"`
	Status int       `json:"status,omitempty"`
	Error  string    `json:"error,omitempty"`
	// Cause is a short code for why it failed (see CauseOf), or empty.
	Cause string `json:"cause,omitempty"`
	// Seconds the service asked to wait.
	RetryAfter float64 `json:"retryAfter,omitempty"`
}

// TraceRow is what happened to a message in one module of one step.
type TraceRow struct {
	StepID string   `json:"stepId"`
	Kind   string   `json:"kind"`
	Module string   `json:"module"`
	Result string   `json:"result"`
	Ms     *float64 `json:"ms"`
	// Filter rows. Option is the check that filtered, and Detail a plain phrase
	// about the value, or empty.
	Option    string `json:"option,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Inverted  bool   `json:"inverted,omitempty"`
	Unchecked bool   `json:"unchecked,omitempty"`
	Rescued   bool   `json:"rescued,omitempty"`
	Skipped   bool   `json:"skipped,omitempty"`
	// Annotate rows: the fields the module added, as name and text.
	Fields [][2]string `json:"fields,omitempty"`
	Links  []string    `json:"links,omitempty"`
	// Send rows.
	Receiver string `json:"receiver,omitempty"`
	Tries    []Try  `json:"tries,omitempty"`

	// The send failed in a way worth trying again at the next start.
	pending bool
}

// TraceHead is what names a message, taken before any step can change it.
type TraceHead struct {
	At                                  time.Time
	Source, Link                        string
	Freq, Level                         *float64
	Tail, Flight, Hex, Label, Sublabel  string
	BlockID, MsgNo, From, Station, Text string
}

// Trace is what happened to one message. It is filled as the message goes
// through the steps, and by a delayed send after that.
type Trace struct {
	mu   sync.Mutex
	Head TraceHead
	Rows []TraceRow
	// Set by whoever stores the trace; "" until then.
	ID string
	// The raw-line sequence number, 0 when there is none.
	Seq int64
	// What the annotators said of the aircraft, and how far away it is.
	Type, Operator string
	Dist           *float64

	State, StepID, Option, Detail string
	Unchecked                     []string
	TookMs                        float64
	ProcessedAt                   time.Time

	// Delayed sends that are not done.
	open int
	// Process has returned.
	ended bool
	// Nothing more will change, and the state is final.
	settled bool
	// A send failed that the next start may try again, and Work has not said
	// yet whether it will.
	undecided bool
	// The message has been counted.
	counted  bool
	onChange func(*Trace)
}

// NewTrace makes an empty trace.
func NewTrace() *Trace { return &Trace{State: StateFinished} }

// OnChange sets what is called, with the lock not held, whenever the trace
// changes after Process ends. It is also called once at the end.
func (t *Trace) OnChange(f func(*Trace)) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.onChange = f
	t.mu.Unlock()
}

// Begin sets the rows to make, all not reached, and the head.
func (t *Trace) Begin(head TraceHead, rows []TraceRow) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.Head, t.Rows = head, rows
	t.mu.Unlock()
}

// Edit changes row i. A nil trace or an index out of range does nothing.
func (t *Trace) Edit(i int, change func(*TraceRow)) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if i >= 0 && i < len(t.Rows) {
		change(&t.Rows[i])
	}
	t.mu.Unlock()
}

// Wait marks send row i as held back by a delay: the trace stays open until Done.
func (t *Trace) Wait(i int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if i >= 0 && i < len(t.Rows) {
		t.Rows[i].Result, t.Rows[i].pending = ResultWaiting, false
		t.open++
	}
	t.mu.Unlock()
}

// Done ends the waiting of one delayed send, which has set its row. Only a
// send that Wait marked is done, and Receivers calls Wait first, which is what
// keeps open from going wrong.
func (t *Trace) Done() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.open > 0 {
		t.open--
	}
	t.changed()
}

// EndProcess is called when Process returns. unsent means a send failed that
// the next start may try again: the trace is final once Work has said whether
// it is held (Hold or Settle).
func (t *Trace) EndProcess(took time.Duration, unsent bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.ended, t.TookMs, t.ProcessedAt = true, float64(took.Microseconds())/1000, time.Now()
	t.undecided = unsent
	t.changed()
}

// Hold leaves the failed sends for the next start.
func (t *Trace) Hold() {
	if t == nil {
		return
	}
	t.mu.Lock()
	for i := range t.Rows {
		if t.Rows[i].pending && t.Rows[i].Result == ResultFailed {
			t.Rows[i].Result = ResultHeld
		}
	}
	t.undecided = false
	t.changed()
}

// Settle says a failed send will not be tried again.
func (t *Trace) Settle() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.undecided = false
	t.changed()
}

// Settled reports whether the state is final.
func (t *Trace) Settled() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.settled
}

// changed works out the state and tells the listener. It is called with the
// lock held and releases it.
func (t *Trace) changed() {
	t.settle()
	f := t.onChange
	if !t.ended {
		f = nil
	}
	t.mu.Unlock()
	if f != nil {
		f(t)
	}
}

// settle works out the state from the rows, and whether it is final.
func (t *Trace) settle() {
	t.state()
	t.settled = t.ended && t.open == 0 && !t.undecided
}

func (t *Trace) state() {
	t.State, t.StepID, t.Option, t.Detail, t.Unchecked = StateFinished, "", "", "", nil
	var sent, failed, waiting, held, would bool
	var failedStep, heldStep string
	for _, r := range t.Rows {
		if r.Unchecked && r.Kind == KindFilter && !slices.Contains(t.Unchecked, r.StepID) {
			t.Unchecked = append(t.Unchecked, r.StepID)
		}
		switch r.Result {
		case ResultFiltered:
			if r.Kind == KindFilter {
				t.State, t.StepID, t.Option, t.Detail = StateFiltered, r.StepID, r.Option, r.Detail
				return
			}
		case ResultSent:
			sent = true
		case ResultFailed:
			// A failed lookup is shown on its row; only a send that failed makes the message Failed.
			if r.Kind != KindSend {
				continue
			}
			if !failed {
				failedStep = r.StepID
			}
			failed = true
		case ResultHeld:
			if !held {
				heldStep = r.StepID
			}
			held = true
		case ResultWaiting:
			waiting = true
		case ResultWouldSend:
			would = true
		}
	}
	switch {
	case held:
		t.State, t.StepID = StateHeld, heldStep
	case failed:
		t.State, t.StepID = StateFailed, failedStep
	case waiting:
		t.State = StateWaiting
	case sent:
		t.State = StateSent
	case would:
		t.State = StateWouldSend
	}
}

// Snapshot is a copy that nothing else changes.
func (t *Trace) Snapshot() *Trace {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.snapshot()
}

// SnapshotClaim is Snapshot, and says whether this call is the one that is to
// count the message: true once, to the first caller whose copy is settled. The
// copy and the claim are made together, so what is counted is the copy that
// settled.
func (t *Trace) SnapshotClaim() (snap *Trace, claimed bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	snap = t.snapshot()
	if t.settled && !t.counted {
		t.counted, claimed = true, true
	}
	return snap, claimed
}

// snapshot is Snapshot with the lock held. A copy is counted already, so it
// cannot be claimed.
func (t *Trace) snapshot() *Trace {
	c := &Trace{Head: t.Head, ID: t.ID, Seq: t.Seq, Type: t.Type, Operator: t.Operator, Dist: t.Dist,
		State: t.State, StepID: t.StepID, Option: t.Option, Detail: t.Detail, Unchecked: slices.Clone(t.Unchecked),
		TookMs: t.TookMs, ProcessedAt: t.ProcessedAt, settled: t.settled, ended: t.ended, counted: true}
	c.Rows = make([]TraceRow, len(t.Rows))
	for i, r := range t.Rows {
		r.Fields = slices.Clone(r.Fields)
		r.Links = slices.Clone(r.Links)
		r.Tries = slices.Clone(r.Tries)
		c.Rows[i] = r
	}
	return c
}

// SetID gives the trace the id its record is stored under, once.
func (t *Trace) SetID(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ID == "" {
		t.ID = id
	}
}

// SendRef is one send row of a trace, for the code that sends. A nil ref and a
// ref to no trace do nothing.
type SendRef struct {
	T *Trace
	I int
	// The status of the last reply, noted through the request's context.
	status atomic.Int32
}

// TakeStatus returns the noted status and forgets it.
func (r *SendRef) TakeStatus() int {
	if r == nil {
		return 0
	}
	return int(r.status.Swap(0))
}

// AddTry records one attempt.
func (r *SendRef) AddTry(try Try) {
	if r == nil {
		return
	}
	r.T.Edit(r.I, func(row *TraceRow) { row.Tries = append(row.Tries, try) })
}

// Result sets how the send ended. pending means it will be tried again at the
// next start.
func (r *SendRef) Result(result string, pending bool) {
	if r == nil {
		return
	}
	r.T.Edit(r.I, func(row *TraceRow) {
		row.Result, row.pending = result, pending
		var ms float64
		for _, t := range row.Tries {
			ms += t.Ms
		}
		if len(row.Tries) > 0 {
			row.Ms = &ms
		}
	})
}

// Wait marks the send as held back by its receiver's delay.
func (r *SendRef) Wait() {
	if r != nil {
		r.T.Wait(r.I)
	}
}

// Done ends the wait: the send is over, whatever its result.
func (r *SendRef) Done() {
	if r != nil {
		r.T.Done()
	}
}

// Again sets a delayed send that failed back to waiting.
func (r *SendRef) Again() {
	if r == nil {
		return
	}
	r.T.Edit(r.I, func(row *TraceRow) { row.Result, row.pending = ResultWaiting, false })
}

// Dropped ends a delayed send that will not be made, and says why in plain
// words. It is failed, not held: delayed sends are in memory only, so nothing of
// it is left for the next start.
func (r *SendRef) Dropped(why string) {
	if r == nil {
		return
	}
	// No Cause on purpose: why is already plain words and no network call failed.
	r.AddTry(Try{At: time.Now(), Error: why})
	r.Result(ResultFailed, false)
	r.Done()
}

// Outcome is how a message ended, for the page.
type Outcome struct {
	State  string `json:"state"`
	StepID string `json:"stepId,omitempty"`
	// The check that filtered it, and a plain phrase about the value.
	Option string `json:"option,omitempty"`
	Detail string `json:"detail,omitempty"`
	// Steps whose check could not be made.
	Unchecked []string `json:"unchecked,omitempty"`
}

// Outcome is the state of a snapshot.
func (t *Trace) Outcome() Outcome {
	return Outcome{State: t.State, StepID: t.StepID, Option: t.Option, Detail: t.Detail, Unchecked: t.Unchecked}
}

// The fields that name an aircraft's type and owner, from the annotators that
// look it up, in the order they are preferred.
var (
	aircraftTypeFields     = []string{"Tar1090Annotator.AircraftType", "ADSBProvidersAnnotator.AircraftType"}
	aircraftOperatorFields = []string{"Tar1090Annotator.AircraftOwnerOperator", "ADSBProvidersAnnotator.AircraftOwnerOperator"}
)

// NoteAircraft takes the aircraft's type and owner from what the annotators
// added to m, unless it has them already. They are text from a service.
func (t *Trace) NoteAircraft(m APMessage) {
	if t == nil {
		return
	}
	first := func(fields []string) string {
		for _, field := range fields {
			if s, _ := m[field].(string); s != "" {
				return CleanRemoteText(s)
			}
		}
		return ""
	}
	typ, operator := first(aircraftTypeFields), first(aircraftOperatorFields)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.Type == "" {
		t.Type = typ
	}
	if t.Operator == "" {
		t.Operator = operator
	}
}

// SetDist notes how far the aircraft is, in nautical miles. 0 is not known.
func (t *Trace) SetDist(nm float64) {
	if t == nil || nm == 0 {
		return
	}
	t.mu.Lock()
	t.Dist = &nm
	t.mu.Unlock()
}

// The most characters a head keeps of a message's text, and of each other field.
// Hundreds of heads are kept and sent as one list, and a feed may send a line of
// about a megabyte. The longest real texts have a few thousand.
const (
	headTextLimit  = 8192
	headFieldLimit = 256
)

// HeadOf reads what names a message from its fields. summary may be nil.
func HeadOf(m APMessage, summary *Summary, since time.Time) TraceHead {
	field := func(name string) string {
		return Trunc(headFieldLimit, GetAPMessageCommonFieldAsString(m, name))
	}
	h := TraceHead{
		Source:   field("SourceTag"),
		Tail:     field("TailCode"),
		Flight:   field("FlightNumber"),
		Hex:      field("ICAO"),
		Label:    field("Label"),
		Sublabel: field("Sublabel"),
		MsgNo:    field("MessageNumber"),
		From:     field("From"),
		Station:  field("StationId"),
		Text:     Trunc(headTextLimit, GetAPMessageCommonFieldAsString(m, "MessageText")),
		At:       since,
	}
	if level, ok := SignalLevel(m); ok {
		h.Level = &level
	}
	if mhz := FrequencyMHz(m); mhz != 0 {
		h.Freq = &mhz
	}
	if summary != nil {
		h.Link, h.BlockID = "ACARS", Trunc(headFieldLimit, summary.Block)
		if summary.Source == "vdlm2" {
			h.Link = "VDL2"
		}
		if !summary.At.IsZero() {
			h.At = summary.At
		}
	}
	if h.At.IsZero() {
		h.At = time.Now()
	}
	return h
}

// SignalLevel is the message's signal level in dB. 0 dB is a level; ok is false
// for a message whose decoder sent none. Every reader of the level uses this.
func SignalLevel(m APMessage) (level float64, ok bool) {
	switch v := m[ACARSProcessorPrefix+"SignalLeveldB"].(type) {
	case float64, int, int64, uint64:
		// The decoders write a float; a string is not a level.
		return ToFloat(v)
	}
	return 0, false
}

// FrequencyMHz is the message's frequency, or 0 if it has none. FrequencyHz is
// an integer, which the float getter does not read. The types it reads are
// float64 (MHz or Hz), int and int64 (Hz): decoders feed JSON, and the message
// fields are those types. int32, uint and json.Number are not read.
func FrequencyMHz(m APMessage) float64 {
	if mhz := GetAPMessageCommonFieldAsFloat64(m, "FrequencyMHz"); mhz != 0.0 {
		return mhz
	}
	switch hz := m[ACARSProcessorPrefix+"FrequencyHz"].(type) {
	case int:
		return float64(hz) / 1e6
	case int64:
		return float64(hz) / 1e6
	case float64:
		return hz / 1e6
	}
	return 0
}
