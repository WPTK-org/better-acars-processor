package main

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

	"github.com/fatih/color"
	log "github.com/sirupsen/logrus"
)

// filterAction is the word for what happened to a message. It is coloured when
// it is logged: at start there is no config to say whether to.
func filterAction(filtered bool) string {
	if filtered {
		return Custom(color.New(color.FgYellow), "filtered")
	}
	return Custom(color.New(color.FgCyan), "finished")
}

// processor handles one message. unsent means a send failed that is worth
// trying again later.
type processor func(APMessageQeueueItem) (unsent bool)

// Most starts a message is processed at while a send of it keeps failing.
const maxSendStarts = 3

// startWorkers runs the workers, which call process with each queued message
// until ctx is cancelled.
func startWorkers(ctx context.Context, running *sync.WaitGroup, apm chan APMessageQeueueItem, process processor) {
	for range config.ACARSProcessorSettings.ACARSHub.MaxConcurrentRequests {
		running.Go(func() { work(ctx, apm, process) })
	}
}

// work is one worker. A stop (ctx) lets it finish its message; shutdownContext
// is what cancels that too.
func work(ctx context.Context, apm chan APMessageQeueueItem, process processor) {
	for ctx.Err() == nil && shutdownContext.Err() == nil {
		var message APMessageQeueueItem
		var open bool
		select {
		case <-ctx.Done():
			return
		case message, open = <-apm:
		}
		// Both may have been ready, and the select picks either.
		if !open || ctx.Err() != nil || shutdownContext.Err() != nil {
			return
		}
		*message.Message.row().started = time.Now()
		unsent := recoverProcessing(message, process)
		// A stop cancels the sends, so leave the message for the next start.
		if shutdownContext.Err() != nil {
			return
		}
		if unsent && keepForNextStart(message.Message) {
			continue
		}
		// Also after a panic, so the message is not tried again at every start.
		markProcessed(message)
	}
}

// recoverProcessing keeps a panic on one message from ending the program.
func recoverProcessing(message APMessageQeueueItem, process processor) (unsent bool) {
	defer func() {
		if r := recover(); r != nil {
			panics.Add(1)
			log.Error(Attention("panic while processing a message, skipping it: %v\n%s", r, debug.Stack()))
		}
	}()
	return process(message)
}

// pipeline is the steps of a config, ready to run.
type pipeline struct {
	steps []pipelineStep
	state *store
	// Set for a replay or dry run: receivers are not called, and in a replay
	// neither are annotators.
	noSend, noAnnotate bool
	// Set for a dry replay, which runs the LLM annotator all the same.
	askModels bool
	// nil without the HTTP server.
	feed *messageFeed
	// Set when positions are kept.
	tracks bool
}

// pipelineStep is a step and the kinds of work it has.
type pipelineStep struct {
	ProcessingStep
	filters, annotates, sends bool
}

// newPipeline prepares steps to run with the modules' state kept in state.
func newPipeline(steps []ProcessingStep, state *store) *pipeline {
	p := &pipeline{state: state}
	for _, s := range steps {
		p.steps = append(p.steps, stepKinds(s))
	}
	return p
}

func stepKinds(s ProcessingStep) pipelineStep {
	return pipelineStep{
		ProcessingStep: s,
		filters:        !reflect.ValueOf(s.Filter).IsZero(),
		annotates:      !reflect.ValueOf(s.Annotate).IsZero(),
		sends:          !reflect.ValueOf(s.Send).IsZero(),
	}
}

// process runs one message through the steps.
func (p *pipeline) process(message APMessageQeueueItem) (unsent bool) {
	start := time.Now()
	var id string
	if message.Message != nil {
		saved := message.Message.row()
		// Whole seconds: a database may keep no more.
		id = fmt.Sprintf("%t/%d/%d", saved.ref.vdlm2, saved.ref.id, saved.created.Unix())
	}
	var filtered, skipped bool
	var stoppedStep int
	var stoppedBy string
	// Where the message stopped, if it did.
	stopped := Content(" after all %d steps", len(p.steps))
	// Set by a step with SkipRemainingFilters.
	var skipFilters bool
	// The message has been redacted and nothing added since.
	var redacted bool
	// A step has redacted it, so its identifiers are gone or made up, whatever
	// was added since.
	var anonymised bool
	// What names the aircraft, noted as it turns up, for a step that redacts.
	var known []identity
	redacts := slices.ContainsFunc(p.steps, func(s pipelineStep) bool { return s.Redact.Enabled })
	if redacts {
		known = identities(message.APMessage)
		if message.Message != nil {
			known = append(known, message.Message.identity())
		}
	}
	seen := message.seen
	seen.read(message.APMessage)
	// Iterate through each step and execute every filter, annotator
	// and receiver.
	for stepNum, s := range p.steps {
		// Make it human-friendly
		stepNum++
		// s is a copy, so this is this message's alone.
		s.Filter.LLM.received, s.Annotate.LLM.received = message.since, message.since
		if s.filters && skipFilters {
			selectFields(message.APMessage, s.Filter.SelectedFields)
		} else if s.filters {
			name, filter, sure, err := s.Filter.run(p.state, message.APMessage, seen)
			skipFilters = s.Filter.SkipRemainingFilters && sure
			if err != nil {
				// The filters take FilterOnFailure into account, so we
				// only warn here.
				log.Warn(Attention("error filtering with %s in step number %d: %s", name, stepNum, err))
			}
			if filter {
				filtered = true
				// The name ends in the reason, which is not for counting.
				module, _, _ := strings.Cut(name, "(")
				filteredBy.add(stepModule{stepNum, module})
				stoppedStep, stoppedBy = stepNum, module
				stopped = Content(" in step %d by ", stepNum) + Emphasised(name)
				break
			}
		}
		// A replay looks nothing up, but a dry one asks the model.
		annotate := s.Annotate
		if p.noAnnotate {
			annotate = AnnotateStep{}
			if p.askModels {
				annotate.LLM = s.Annotate.LLM
			}
		}
		annotates := s.annotates && slices.ContainsFunc(annotate.modules(), Annotator.Configured)
		if s.annotates {
			if redacts {
				message.APMessage[seenKey] = &known
			}
			// A hash from an earlier step is no use to a lookup service and is
			// not sent to one.
			hashes := APMessage{}
			if anonymised {
				for _, name := range identifierFields {
					if value, ok := message.APMessage[ACARSProcessorPrefix+name]; ok {
						hashes[ACARSProcessorPrefix+name] = value
						message.APMessage[ACARSProcessorPrefix+name] = ""
					}
				}
			}
			message.APMessage = annotate.Annotate(p.state, message.APMessage)
			delete(message.APMessage, seenKey)
			for field, value := range hashes {
				if asText(message.APMessage[field]) == "" {
					message.APMessage[field] = value
				}
			}
			if redacts {
				known = append(known, identities(message.APMessage)...)
			}
			// The geofence and the tracks keep the aircraft's own name, not
			// the made-up one a redacted message has.
			tail, icao := seen.tail, seen.icao
			seen.read(message.APMessage)
			if anonymised {
				seen.tail, seen.icao = tail, icao
			}
		}
		if annotates {
			redacted = false
		}
		if s.Redact.Enabled {
			all := slices.Clone(known)
			for _, id := range known {
				all = append(all, otherForms(p.state, id.flight)...)
			}
			message.APMessage = s.Redact.apply(message.APMessage, all...)
			redacted, anonymised = true, true
		}
		if s.sends && p.noSend {
			// What a redacting config would post is for its user to read first.
			if redacted {
				log.Info(Content("dry run: redacted text in step %d: ", stepNum),
					Note(GetAPMessageCommonFieldAsString(message.APMessage, "MessageText")))
			}
			for _, r := range s.Send.modules() {
				if r.Configured() {
					wouldSend.add(r.Name())
					log.Info(Content("dry run: would send to %s in step %d", r.Name(), stepNum))
				}
			}
		} else if s.sends {
			err := s.Send.Send(p.state, Delivery{Message: message.APMessage, Raw: message.Raw, Step: stepNum, ID: id, skipped: &skipped, redacted: redacted, anonymised: anonymised})
			if err != nil {
				var pending *pendingError
				unsent = unsent || errors.As(err, &pending)
				log.Warn(Attention("error sending to receivers in step number %d: %s", stepNum, err))
			}
		}
	}
	// Running the message again would post to the receiver the kill switch
	// skipped, so it is done with now, also when a stop cut a send short.
	if skipped && (unsent || shutdownContext.Err() != nil) {
		log.Warn(Attention("the public kill switch skipped a receiver for this message, so the send that failed will not be tried again"))
		markProcessed(message)
		unsent = false
	}
	if !filtered {
		finished.Add(1)
	}
	p.feed.publish(message.APMessage, stoppedStep, stoppedBy)
	if p.tracks {
		recordPosition(seen)
	}
	mt := GetAPMessageCommonFieldAsString(message.APMessage, "MessageText")
	var textPreview string
	if len(mt) > 0 {
		textPreview = Content("message ending in \"") +
			Note(Last20Characters(mt)) +
			Content("\"")

	} else {
		textPreview = Content("message with blank or empty message text")
	}
	log.Info(textPreview,
		Content(" was "),
		filterAction(filtered),
		stopped,
		Content(", took "),
		Note("%.2f seconds", time.Since(start).Seconds()),
		Content(" to process"),
		Content(ingestedAgo(message.APMessage, time.Now())))
	return unsent
}

// keepForNextStart leaves a saved message unprocessed, so that the next start
// sends it again, to every receiver. It reports false when that cannot or will
// no longer happen.
func keepForNextStart(message Message) bool {
	saved := message.row()
	if !config.ACARSProcessorSettings.Database.Enabled || saved.ref.id == 0 {
		return false
	}
	*saved.sendAttempts++
	if *saved.sendAttempts >= maxSendStarts {
		log.Error(Attention("a message could not be sent at %d starts, giving up on it", *saved.sendAttempts))
		updateSaved(message)
		return false
	}
	log.Warn(Attention("a message could not be sent, trying again at the next start"))
	updateSaved(message)
	return true
}

// markProcessed records that a saved message has been handled.
func markProcessed(item APMessageQeueueItem) {
	saved := item.Message.row()
	if saved.ref.id == 0 {
		return
	}
	*saved.finished = time.Now()
	*saved.processed = true
	updateSaved(item.Message)
}

// updateSaved writes a saved message back, empty and false values too, which
// Updates alone would skip.
func updateSaved(message Message) {
	if err := db.Select("*").Updates(message).Error; err != nil {
		log.Error(Attention("unable to update a saved message: %v", err))
	}
}
