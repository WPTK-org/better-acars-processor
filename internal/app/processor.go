package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/fatih/color"
	log "github.com/sirupsen/logrus"
)

// FilterAction is the word for what happened to a message. It is coloured when
// it is logged: at start there is no config to say whether to.
func FilterAction(filtered bool) string {
	if filtered {
		return core.Custom(color.New(color.FgYellow), "filtered")
	}
	return core.Custom(color.New(color.FgCyan), "finished")
}

// Processor handles one message. unsent means a send failed that is worth
// trying again later.
type Processor func(core.APMessageQeueueItem) (unsent bool)

// StartWorkers runs the workers, which call process with each queued message
// until ctx is cancelled.
func StartWorkers(ctx context.Context, running *sync.WaitGroup, apm chan core.APMessageQeueueItem, process Processor) {
	for range core.Settings.ACARSHub.MaxConcurrentRequests {
		running.Go(func() { Work(ctx, apm, process) })
	}
}

// Work is one worker. A stop (ctx) lets it finish its message; the shutdown
// context of its run is what cancels that too. It is read once: a worker that
// outlives its run must not take the next run's for its own.
func Work(ctx context.Context, apm chan core.APMessageQeueueItem, process Processor) {
	shutdown := core.Shutdown()
	for ctx.Err() == nil && shutdown.Err() == nil {
		var message core.APMessageQeueueItem
		var open bool
		select {
		case <-ctx.Done():
			return
		case message, open = <-apm:
		}
		// Both may have been ready, and the select picks either.
		if !open || ctx.Err() != nil || shutdown.Err() != nil {
			return
		}
		started := time.Now()
		*message.Message.Row().Started = &started
		unsent := recoverProcessing(message, process)
		// A stop cancels the sends, so leave the message for the next start.
		if shutdown.Err() != nil {
			return
		}
		if unsent {
			if keepForNextStart(message) {
				message.Trace.Hold()
				continue
			}
			message.Trace.Settle()
		}
		// Also after a panic, so the message is not tried again at every start.
		MarkProcessed(message)
	}
}

// recoverProcessing keeps a panic on one message from ending the program.
func recoverProcessing(message core.APMessageQeueueItem, process Processor) (unsent bool) {
	defer func() {
		if r := recover(); r != nil {
			Panics.Add(1)
			message.Trace.Settle()
			log.Error(core.Attention("panic while processing a message, skipping it: %v\n%s", r, debug.Stack()))
		}
	}()
	return process(message)
}

// pipeline is the steps of a config, ready to run.
type pipeline struct {
	steps []config.PipelineStep
	state *core.Store
	// Set for a replay or dry run: receivers are not called, and in a replay
	// neither are annotators.
	NoSend, noAnnotate bool
	// Set for a dry replay, which runs the LLM annotator all the same.
	askModels bool
	// Set when positions are kept.
	Tracks bool
	// Where finished traces go, nil to keep none. RunID is shown with each.
	Records *RecordStore
	RunID   int
	// Where what each annotator added goes, nil to keep none, and the hash of each
	// annotator module's options by step, which a replay checks before it uses them.
	Lines  *Lines
	hashes []map[string]string
	// Set for a replay of recorded lines: what the annotators added to the line
	// numbered seq when it was recorded. A module whose options are the same
	// now gets that in place of a lookup, and the others are skipped.
	recorded func(seq int64) Annotations
	// Where a finished trace goes when there are no Records: a replay's rows.
	OnTrace func(*core.Trace)
	// The id of each step, from the run.
	ids []string
	// The shutdown context of the run this was made for.
	shutdown context.Context
	// The trace rows of a message that reaches no step, and where each step's
	// rows begin in them.
	template []core.TraceRow
	rows     []stepRows
}

// withLines has the pipeline hand what its annotators add to lines. It reads the
// options of the annotators once, here.
func (p *pipeline) withLines(lines *Lines) {
	p.Lines = lines
	if lines == nil {
		return
	}
	p.hashSteps()
}

// hashSteps reads the options of the annotators once, as the recording does, so
// that a replay can tell whether a recorded annotation was made with them.
func (p *pipeline) hashSteps() {
	p.hashes = make([]map[string]string, len(p.steps))
	for i := range p.steps {
		p.hashes[i] = map[string]string{}
		for _, m := range p.steps[i].Annotate.Modules() {
			p.hashes[i][m.Name()] = optionsHash(m)
		}
	}
}

// stepRows is where the rows of a step begin in the pipeline's template, -1
// for a kind the step has none of.
type stepRows struct {
	filter, annotate, redact, send int
	// The names of its receivers, in the order of the send rows.
	recipients []string
}

// NewPipeline prepares steps to run with the modules' state kept in state.
func NewPipeline(steps []config.ProcessingStep, state *core.Store) *pipeline {
	return newPipeline(steps, state, StepIDs(len(steps)))
}

// newPipeline is NewPipeline with the ids that the run made for the steps.
func newPipeline(steps []config.ProcessingStep, state *core.Store, ids []string) *pipeline {
	p := &pipeline{state: state, ids: ids, shutdown: core.Shutdown()}
	for _, s := range steps {
		p.steps = append(p.steps, config.StepKinds(s))
	}
	p.makeTemplate()
	return p
}

// StepIDs are the ids of n steps: s1 to sN. A run makes them when it starts, and
// every record and count of the run names a step by one.
// shortcut: the position of the step; Apply is to keep the id of a step that
// stays, once there is a draft to carry them across.
func StepIDs(n int) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("s%d", i+1)
	}
	return ids
}

// makeTemplate lists a row for each module of each step, none reached yet.
func (p *pipeline) makeTemplate() {
	add := func(id, kind, module string) int {
		p.template = append(p.template, core.TraceRow{StepID: id, Kind: kind, Module: module, Result: core.ResultNotReached})
		return len(p.template) - 1
	}
	named := map[string]int{}
	for i := range p.steps {
		s, id, r := &p.steps[i], p.ids[i], stepRows{filter: -1, annotate: -1, redact: -1, send: -1}
		if s.Filters {
			r.filter = len(p.template)
			for _, m := range s.Filter.Modules() {
				if m.Configured() {
					add(id, core.KindFilter, m.Name())
				}
			}
		}
		if s.Annotates {
			r.annotate = len(p.template)
			for _, m := range s.Annotate.Modules() {
				if m.Configured() {
					add(id, core.KindAnnotate, m.Name())
				}
			}
		}
		if s.Redact.Enabled {
			r.redact = add(id, core.KindRedact, "Redact")
		}
		if s.Sends {
			r.send = len(p.template)
			for _, m := range s.Send.Modules() {
				if m.Configured() {
					p.template[add(id, core.KindSend, m.Name())].Receiver = m.Info().Block
					name := receivers.Recipient(m)
					named[name]++
					r.recipients = append(r.recipients, name)
				}
			}
		}
		p.rows = append(p.rows, r)
	}
	// Receivers with the same settings cannot be told apart at the next start, and
	// what they send can differ by what is done before them. So none has a name.
	for _, r := range p.rows {
		for i, name := range r.recipients {
			if named[name] > 1 {
				r.recipients[i] = ""
			}
		}
	}
}

// Process runs one message through the steps. unsent also when the run ended
// before the last of them.
func (p *pipeline) Process(message core.APMessageQeueueItem) (unsent bool) {
	start := time.Now()
	trace := message.Trace
	if trace == nil {
		trace = core.NewTrace()
		message.Trace = trace
	}
	trace.Begin(traceHead(message), slices.Clone(p.template))
	if p.Records != nil {
		trace.OnChange(p.Records.Hook(p.RunID))
	} else if p.OnTrace != nil {
		trace.OnChange(p.OnTrace)
	}
	// Registered here so that a panic in a step still ends the trace.
	defer func() { trace.EndProcess(time.Since(start), unsent) }()
	var id string
	// Noted anew, so that no name stays that this config does not have.
	var had []string
	var sentTo *string
	if message.Message != nil {
		saved := message.Message.Row()
		sentTo, had = saved.SentTo, strings.Fields(*saved.SentTo)
		*sentTo = ""
		// Whole seconds: a database may keep no more.
		id = fmt.Sprintf("%t/%d/%d", saved.Ref.VDLM2, saved.Ref.ID, saved.Created.Unix())
	}
	var filtered, skipped bool
	// Where the message stopped, if it did.
	stopped := core.Content(" after all %d steps", len(p.steps))
	// The run ended before the message reached all its steps.
	var cut bool
	over := func() bool {
		if p.shutdown.Err() != nil {
			cut, unsent = true, true
		}
		return cut
	}
	// Set by a step with SkipRemainingFilters.
	var skipFilters bool
	// The message has been redacted and nothing added since.
	var redacted bool
	// A step has redacted it, so its identifiers are gone or made up, whatever
	// was added since.
	var anonymised bool
	// What names the aircraft and its owner, noted as it turns up, for a step
	// that redacts and for public receivers that hide owner names.
	var known []core.Identity
	redacts := slices.ContainsFunc(p.steps, func(s config.PipelineStep) bool { return s.Redact.Enabled })
	notes := redacts || core.Settings.HideOwnerNamesFromPublic
	if notes {
		known = core.Identities(message.APMessage)
		if message.Message != nil {
			known = append(known, message.Message.Identity())
		}
	}
	// What the annotators add, for the ring and the recording. A line that came
	// from the database has no number and is not kept.
	var added Annotations
	seq := trace.Seq
	defer func() { p.Lines.Annotated(seq, added) }()
	seen := message.Seen
	seen.Read(message.APMessage)
	// Iterate through each step and execute every filter, annotator
	// and receiver.
	for stepNum, s := range p.steps {
		if over() {
			break
		}
		// Make it human-friendly
		stepNum++
		// s is a copy, so this is this message's alone.
		s.Filter.LLM.Received, s.Annotate.LLM.Received = message.Since, message.Since
		if s.Filters && skipFilters {
			core.SelectFields(message.APMessage, s.Filter.SelectedFields)
			p.skipRows(trace, stepNum)
		} else if s.Filters {
			var rows []core.TraceRow
			name, filter, sure, err := s.Filter.RunTraced(p.state, message.APMessage, seen, &rows)
			for k, row := range rows {
				row.StepID = p.ids[stepNum-1]
				trace.Edit(p.rows[stepNum-1].filter+k, func(r *core.TraceRow) { *r = row })
			}
			skipFilters = s.Filter.SkipRemainingFilters && sure
			if err != nil {
				// The filters take FilterOnFailure into account, so we
				// only warn here. The error names the filter.
				log.Warn(core.Attention("error filtering in step number %d: %s", stepNum, err))
			}
			if filter {
				filtered = true
				// The name ends in the reason, which is not for counting.
				module, _, _ := strings.Cut(name, "(")
				FilteredBy.Add(StepModule{stepNum, module})
				stopped = core.Content(" in step %d by ", stepNum) + core.Emphasised(name)
				break
			}
		}
		if over() {
			break
		}
		// A replay looks nothing up, but a dry one asks the model.
		annotate := s.Annotate
		if p.noAnnotate {
			annotate = annotators.AnnotateStep{}
			if p.askModels {
				annotate.LLM = s.Annotate.LLM
			}
		}
		annotates := s.Annotates && slices.ContainsFunc(annotate.Modules(), core.Annotator.Configured)
		if s.Annotates {
			if notes {
				message.APMessage[core.SeenKey] = &known
			}
			// A hash from an earlier step is no use to a lookup service and is
			// not sent to one.
			hashes := core.APMessage{}
			if anonymised {
				for _, name := range receivers.IdentifierFields {
					if value, ok := message.APMessage[core.ACARSProcessorPrefix+name]; ok {
						hashes[core.ACARSProcessorPrefix+name] = value
						message.APMessage[core.ACARSProcessorPrefix+name] = ""
					}
				}
			}
			var rows []core.TraceRow
			if p.recorded != nil {
				message.APMessage, rows = p.recordedAnnotations(seq, stepNum, message.APMessage)
				// What was recorded un-redacts the message as a lookup would.
				annotates = annotates || len(rows) > 0
			} else {
				message.APMessage = annotate.AnnotateTraced(p.state, message.APMessage, &rows)
			}
			p.annotated(trace, stepNum, rows)
			if p.Lines != nil && seq != 0 {
				added = p.noteAdded(added, stepNum, rows, message.APMessage)
			}
			trace.NoteAircraft(message.APMessage)
			delete(message.APMessage, core.SeenKey)
			for field, value := range hashes {
				if core.AsText(message.APMessage[field]) == "" {
					message.APMessage[field] = value
				}
			}
			if notes {
				known = append(known, core.Identities(message.APMessage)...)
			}
			// The geofence keeps the aircraft's own name, not the made-up one
			// a redacted message has.
			tail, icao := seen.Tail, seen.ICAO
			seen.Read(message.APMessage)
			if anonymised {
				seen.Tail, seen.ICAO = tail, icao
			}
		}
		if annotates {
			redacted = false
		}
		if s.Redact.Enabled {
			all := slices.Clone(known)
			for _, id := range known {
				all = append(all, receivers.OtherForms(p.state, id.Flight)...)
			}
			began := time.Now()
			message.APMessage = s.Redact.Apply(message.APMessage, all...)
			ms := float64(time.Since(began).Microseconds()) / 1000
			trace.Edit(p.rows[stepNum-1].redact, func(r *core.TraceRow) { r.Result, r.Ms = core.ResultApplied, &ms })
			redacted, anonymised = true, true
		}
		if over() {
			break
		}
		if s.Sends && p.NoSend {
			// What a redacting config would post is for its user to read first.
			if redacted {
				log.Info(core.Content("dry run: redacted text in step %d: ", stepNum),
					core.Note(core.GetAPMessageCommonFieldAsString(message.APMessage, "MessageText")))
			}
			row := p.rows[stepNum-1].send
			for _, r := range s.Send.Modules() {
				if r.Configured() {
					trace.Edit(row, func(r *core.TraceRow) { r.Result = core.ResultWouldSend })
					row++
					WouldSend.Add(r.Name())
					log.Info(core.Content("dry run: would send to %s in step %d", r.Name(), stepNum))
				}
			}
		} else if s.Sends {
			var owners []string
			for _, id := range known {
				owners = append(owners, id.Owner)
			}
			err := s.Send.Send(p.state, core.Delivery{Owners: owners, Message: message.APMessage, From: seen.From, Raw: message.Raw, Step: stepNum, ID: id, Skipped: &skipped, Had: had, SentTo: sentTo, Names: p.rows[stepNum-1].recipients, Redacted: redacted, Anonymised: anonymised, Trace: trace, SendRow: p.rows[stepNum-1].send})
			if err != nil {
				var pending *core.PendingError
				unsent = unsent || errors.As(err, &pending)
				log.Warn(core.Attention("error sending to receivers in step number %d: %s", stepNum, err))
			}
		}
	}
	// Running the message again would post to the receiver the kill switch
	// skipped, so it is done with now, also when a stop cut a send short.
	if skipped && (unsent || p.shutdown.Err() != nil) {
		log.Warn(core.Attention("the public kill switch skipped a receiver for this message, so the send that failed will not be tried again"))
		MarkProcessed(message)
		unsent = false
	}
	if cut {
		return unsent
	}
	if !filtered {
		Finished.Add(1)
	}
	trace.SetDist(core.GetAPMessageCommonFieldAsFloat64(message.APMessage, "AircraftDistanceNm"))
	// Tracks name aircraft and where they were to anyone who reaches the server,
	// so none are kept when a step redacts: also not of a message that a filter
	// stopped before it was redacted, such as a copy of one that was.
	if p.Tracks && !redacts {
		RecordPosition(seen)
	}
	mt := core.GetAPMessageCommonFieldAsString(message.APMessage, "MessageText")
	var textPreview string
	if len(mt) > 0 {
		textPreview = core.Content("message ending in \"") +
			core.Note(core.Last20Characters(mt)) +
			core.Content("\"")

	} else {
		textPreview = core.Content("message with blank or empty message text")
	}
	log.Info(textPreview,
		core.Content(" was "),
		FilterAction(filtered),
		stopped,
		core.Content(", took "),
		core.Note("%.2f seconds", time.Since(start).Seconds()),
		core.Content(" to process"),
		core.Content(core.IngestedAgo(message.APMessage, time.Now())))
	return unsent
}

// keepForNextStart leaves a saved message unprocessed, so that the next start
// sends it again, to the receivers that do not have it. It reports false when that
// cannot or will no longer happen.
func keepForNextStart(item core.APMessageQeueueItem) bool {
	saved := item.Message.Row()
	if !core.Settings.Database.Enabled || saved.Ref.ID == 0 {
		return false
	}
	*saved.SendAttempts++
	if *saved.SendAttempts >= core.MaxSendStarts {
		log.Error(core.Attention("a message could not be sent at %d starts, giving up on it", *saved.SendAttempts))
		return false
	}
	log.Warn(core.Attention("a message could not be sent, trying again at the next start"))
	updateSaved(item)
	return true
}

// MarkProcessed records that a saved message has been handled.
func MarkProcessed(item core.APMessageQeueueItem) {
	saved := item.Message.Row()
	if saved.Ref.ID == 0 {
		return
	}
	finished := time.Now()
	*saved.Finished = &finished
	*saved.Processed = true
	// Only a message that waits needs it.
	*saved.SentTo = ""
	updateSaved(item)
}

// traceHead is what names the message in its trace, taken before a step can
// change it.
func traceHead(message core.APMessageQeueueItem) core.TraceHead {
	if message.Message == nil {
		return core.HeadOf(message.APMessage, nil, message.Since)
	}
	summary := message.Message.Summary()
	return core.HeadOf(message.APMessage, &summary, message.Since)
}

// span is where the rows of a kind begin in the template for step number n
// (from 1), and how many there are.
func (p *pipeline) span(n int, kind string) (start, count int) {
	rows := p.rows[n-1]
	switch kind {
	case core.KindFilter:
		start = rows.filter
	case core.KindAnnotate:
		start = rows.annotate
	}
	if start < 0 {
		return 0, 0
	}
	for start+count < len(p.template) && p.template[start+count].Kind == kind && p.template[start+count].StepID == p.ids[n-1] {
		count++
	}
	return start, count
}

// skipRows marks the filters of a step as left out because an earlier step's
// SkipRemainingFilters says so.
func (p *pipeline) skipRows(trace *core.Trace, n int) {
	start, count := p.span(n, core.KindFilter)
	for i := start; i < start+count; i++ {
		trace.Edit(i, func(r *core.TraceRow) { r.Skipped = true })
	}
}

// annotated puts the rows of the annotators that ran in the trace. A replay
// runs none, and its rows say so.
func (p *pipeline) annotated(trace *core.Trace, n int, rows []core.TraceRow) {
	start, count := p.span(n, core.KindAnnotate)
	for i := start; i < start+count; i++ {
		module := p.template[i].Module
		if k := slices.IndexFunc(rows, func(r core.TraceRow) bool { return r.Module == module }); k >= 0 {
			row := rows[k]
			row.StepID = p.ids[n-1]
			trace.Edit(i, func(r *core.TraceRow) { *r = row })
		} else if p.noAnnotate {
			trace.Edit(i, func(r *core.TraceRow) { r.Result = core.ResultSkipped })
		}
	}
}

// recordedAnnotations adds what the annotators of step n added to the line
// numbered seq when it was recorded, for each module whose options have not
// changed since, and returns m and the trace rows of those modules. The
// others get no row, so the trace says they were skipped. A module that runs
// in a second step is recorded under its name and the step's id; that entry is
// used when there is one, and the plain name otherwise.
func (p *pipeline) recordedAnnotations(seq int64, n int, m core.APMessage) (core.APMessage, []core.TraceRow) {
	by := p.recorded(seq)
	var rows []core.TraceRow
	for _, a := range p.steps[n-1].Annotate.Modules() {
		if !a.Configured() {
			continue
		}
		name := a.Name()
		got, ok := by[name+"@"+p.ids[n-1]]
		if !ok {
			got, ok = by[name]
		}
		if !ok || got.Hash == "" || got.Hash != p.hashes[n-1][name] {
			continue
		}
		var row core.TraceRow
		m, row = annotators.RecordedRow(name, m, got.Fields)
		rows = append(rows, row)
	}
	return m, rows
}

// noteAdded adds to by what the annotators of step n did, from rows and the
// message they annotated. A module is named as it is, and a second step that
// runs the same module has its own entry, named with its step.
// shortcut: a message has no more than one entry per module and step; a replay
// of a changed step order must match by step id, which the options hash covers.
func (p *pipeline) noteAdded(by Annotations, n int, rows []core.TraceRow, annotated core.APMessage) Annotations {
	if by == nil {
		by = Annotations{}
	}
	for _, row := range rows {
		// A module that did not run, or failed and added nothing, has no entry: a
		// replay must not take an empty one for what it added. One that met an error
		// may have added fields all the same (one service of two answered).
		if row.Skipped || row.Result == core.ResultSkipped || row.Result == core.ResultFailed && len(row.Fields) == 0 {
			continue
		}
		name := row.Module
		if _, taken := by[name]; taken {
			name += "@" + p.ids[n-1]
		}
		fields := make(map[string]any, len(row.Fields))
		for _, kv := range row.Fields {
			// The whole value, as a copy: the row holds it cut short, and a later step may
			// change the message while the entry is what the annotator returned.
			fields[kv[0]] = deepCopy(annotated[kv[0]])
			// The row leaves out the old name of a renamed field, which a step may read.
			if old, ok := annotated[core.RenamedFields[kv[0]]]; ok {
				fields[core.RenamedFields[kv[0]]] = deepCopy(old)
			}
		}
		by[name] = Annotation{Hash: p.hashes[n-1][row.Module], Fields: fields}
	}
	return by
}

// deepCopy is v with every map, slice, array and pointer in it copied, so that
// a change to v afterwards does not reach the copy.
func deepCopy(v any) any {
	if v == nil {
		return nil
	}
	return copyValue(reflect.ValueOf(v), 0).Interface()
}

// maxCopyDepth is how deep deepCopy goes. A value that refers to itself has no
// end, and a stack that overflows ends the program, which cannot be recovered.
const maxCopyDepth = 32

func copyValue(v reflect.Value, depth int) reflect.Value {
	if depth > maxCopyDepth && refersOn(v) {
		return tooDeep(v)
	}
	switch v.Kind() {
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		for it := v.MapRange(); it.Next(); {
			out.SetMapIndex(it.Key(), copyValue(it.Value(), depth+1))
		}
		return out
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := range v.Len() {
			out.Index(i).Set(copyValue(v.Index(i), depth+1))
		}
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := range v.Len() {
			out.Index(i).Set(copyValue(v.Index(i), depth+1))
		}
		return out
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(copyValue(v.Elem(), depth+1))
		return out
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(copyValue(v.Elem(), depth+1))
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := range v.NumField() {
			if out.Field(i).CanSet() {
				out.Field(i).Set(copyValue(v.Field(i), depth+1))
			}
		}
		return out
	}
	return v
}

// refersOn reports whether v may lead on to more values, as a map, a slice, a
// pointer or an interface holding one does; an array or a struct ends at its type.
func refersOn(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Map, reflect.Slice, reflect.Pointer:
		return !v.IsNil()
	case reflect.Interface:
		return !v.IsNil() && refersOn(v.Elem())
	}
	return false
}

// tooDeep stands for a value below the depth that is copied: in a place that
// holds any value, the text of what it is, and in a place of a fixed type, that
// type's zero value. The text is not the value printed, as fmt follows a map
// that holds itself until the stack is gone.
func tooDeep(v reflect.Value) reflect.Value {
	// A place typed as error, or as any other interface with methods, cannot
	// hold a text either.
	if v.Kind() != reflect.Interface || !reflect.TypeFor[string]().AssignableTo(v.Type()) {
		return reflect.Zero(v.Type())
	}
	out := reflect.New(v.Type()).Elem()
	out.Set(reflect.ValueOf("<" + v.Elem().Type().String() + ", nested too deeply to keep>"))
	return out
}
