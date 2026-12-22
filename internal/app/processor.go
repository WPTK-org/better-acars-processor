package app

import (
	"context"
	"errors"
	"fmt"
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

// Work is one worker. A stop (ctx) lets it finish its message; shutdownContext
// is what cancels that too.
func Work(ctx context.Context, apm chan core.APMessageQeueueItem, process Processor) {
	for ctx.Err() == nil && core.ShutdownContext.Err() == nil {
		var message core.APMessageQeueueItem
		var open bool
		select {
		case <-ctx.Done():
			return
		case message, open = <-apm:
		}
		// Both may have been ready, and the select picks either.
		if !open || ctx.Err() != nil || core.ShutdownContext.Err() != nil {
			return
		}
		*message.Message.Row().Started = time.Now()
		unsent := recoverProcessing(message, process)
		// A stop cancels the sends, so leave the message for the next start.
		if core.ShutdownContext.Err() != nil {
			return
		}
		if unsent && keepForNextStart(message.Message) {
			continue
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
	// nil without the HTTP server.
	Feed *MessageFeed
	// Set when positions are kept.
	Tracks bool
}

// NewPipeline prepares steps to run with the modules' state kept in state.
func NewPipeline(steps []config.ProcessingStep, state *core.Store) *pipeline {
	p := &pipeline{state: state}
	for _, s := range steps {
		p.steps = append(p.steps, config.StepKinds(s))
	}
	return p
}

// Process runs one message through the steps.
func (p *pipeline) Process(message core.APMessageQeueueItem) (unsent bool) {
	start := time.Now()
	var id string
	if message.Message != nil {
		saved := message.Message.Row()
		// Whole seconds: a database may keep no more.
		id = fmt.Sprintf("%t/%d/%d", saved.Ref.VDLM2, saved.Ref.ID, saved.Created.Unix())
	}
	var filtered, skipped bool
	var stoppedStep int
	var stoppedBy string
	// Where the message stopped, if it did.
	stopped := core.Content(" after all %d steps", len(p.steps))
	// Set by a step with SkipRemainingFilters.
	var skipFilters bool
	// The message has been redacted and nothing added since.
	var redacted bool
	// A step has redacted it, so its identifiers are gone or made up, whatever
	// was added since.
	var anonymised bool
	// What names the aircraft, noted as it turns up, for a step that redacts.
	var known []core.Identity
	redacts := slices.ContainsFunc(p.steps, func(s config.PipelineStep) bool { return s.Redact.Enabled })
	if redacts {
		known = core.Identities(message.APMessage)
		if message.Message != nil {
			known = append(known, message.Message.Identity())
		}
	}
	seen := message.Seen
	seen.Read(message.APMessage)
	// Iterate through each step and execute every filter, annotator
	// and receiver.
	for stepNum, s := range p.steps {
		// Make it human-friendly
		stepNum++
		// s is a copy, so this is this message's alone.
		s.Filter.LLM.Received, s.Annotate.LLM.Received = message.Since, message.Since
		if s.Filters && skipFilters {
			core.SelectFields(message.APMessage, s.Filter.SelectedFields)
		} else if s.Filters {
			name, filter, sure, err := s.Filter.Run(p.state, message.APMessage, seen)
			skipFilters = s.Filter.SkipRemainingFilters && sure
			if err != nil {
				// The filters take FilterOnFailure into account, so we
				// only warn here.
				log.Warn(core.Attention("error filtering with %s in step number %d: %s", name, stepNum, err))
			}
			if filter {
				filtered = true
				// The name ends in the reason, which is not for counting.
				module, _, _ := strings.Cut(name, "(")
				FilteredBy.Add(StepModule{stepNum, module})
				stoppedStep, stoppedBy = stepNum, module
				stopped = core.Content(" in step %d by ", stepNum) + core.Emphasised(name)
				break
			}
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
			if redacts {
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
			message.APMessage = annotate.Annotate(p.state, message.APMessage)
			delete(message.APMessage, core.SeenKey)
			for field, value := range hashes {
				if core.AsText(message.APMessage[field]) == "" {
					message.APMessage[field] = value
				}
			}
			if redacts {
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
			message.APMessage = s.Redact.Apply(message.APMessage, all...)
			redacted, anonymised = true, true
		}
		if s.Sends && p.NoSend {
			// What a redacting config would post is for its user to read first.
			if redacted {
				log.Info(core.Content("dry run: redacted text in step %d: ", stepNum),
					core.Note(core.GetAPMessageCommonFieldAsString(message.APMessage, "MessageText")))
			}
			for _, r := range s.Send.Modules() {
				if r.Configured() {
					WouldSend.Add(r.Name())
					log.Info(core.Content("dry run: would send to %s in step %d", r.Name(), stepNum))
				}
			}
		} else if s.Sends {
			err := s.Send.Send(p.state, core.Delivery{Message: message.APMessage, Raw: message.Raw, Step: stepNum, ID: id, Skipped: &skipped, Redacted: redacted, Anonymised: anonymised})
			if err != nil {
				var pending *core.PendingError
				unsent = unsent || errors.As(err, &pending)
				log.Warn(core.Attention("error sending to receivers in step number %d: %s", stepNum, err))
			}
		}
	}
	// Running the message again would post to the receiver the kill switch
	// skipped, so it is done with now, also when a stop cut a send short.
	if skipped && (unsent || core.ShutdownContext.Err() != nil) {
		log.Warn(core.Attention("the public kill switch skipped a receiver for this message, so the send that failed will not be tried again"))
		MarkProcessed(message)
		unsent = false
	}
	if !filtered {
		Finished.Add(1)
	}
	p.Feed.Publish(message.APMessage, stoppedStep, stoppedBy)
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
// sends it again, to every receiver. It reports false when that cannot or will
// no longer happen.
func keepForNextStart(message core.Message) bool {
	saved := message.Row()
	if !core.Settings.Database.Enabled || saved.Ref.ID == 0 {
		return false
	}
	*saved.SendAttempts++
	if *saved.SendAttempts >= core.MaxSendStarts {
		log.Error(core.Attention("a message could not be sent at %d starts, giving up on it", *saved.SendAttempts))
		updateSaved(message)
		return false
	}
	log.Warn(core.Attention("a message could not be sent, trying again at the next start"))
	updateSaved(message)
	return true
}

// MarkProcessed records that a saved message has been handled.
func MarkProcessed(item core.APMessageQeueueItem) {
	saved := item.Message.Row()
	if saved.Ref.ID == 0 {
		return
	}
	*saved.Finished = time.Now()
	*saved.Processed = true
	updateSaved(item.Message)
}

// updateSaved writes a saved message back, empty and false values too, which
// Updates alone would skip.
func updateSaved(message core.Message) {
	if err := core.DB.Select("*").Updates(message).Error; err != nil {
		log.Error(core.Attention("unable to update a saved message: %v", err))
	}
}
