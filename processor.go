package main

import (
	"context"
	"errors"
	"reflect"
	"runtime/debug"
	"sync"
	"time"

	"github.com/fatih/color"
	log "github.com/sirupsen/logrus"
)

var (
	EmptyFilter    = FilterStep{}
	EmptyAnnotator = AnnotateStep{}
	EmptyReceiver  = ReceiverStep{}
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
		started := time.Now()
		message.ACARSMessage.ProcessingStartedAt, message.VDLM2Message.ProcessingStartedAt = started, started
		unsent := recoverProcessing(message, process)
		// A stop cancels the sends, so leave the message for the next start.
		if shutdownContext.Err() != nil {
			return
		}
		if unsent && keepForNextStart(&message) {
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
			log.Error(Attention("panic while processing a message, skipping it: %v\n%s", r, debug.Stack()))
		}
	}()
	return process(message)
}

// processMessage runs one message through the steps.
func processMessage(message APMessageQeueueItem) (unsent bool) {
	start := time.Now()
	var filter bool
	// Iterate through each step and execute every filter, annotator
	// and receiver.
	var name string
	var err error
	exitStep := len(config.Steps) + 1
	for stepNum, s := range config.Steps {
		// Make it human-friendly
		stepNum++
		if !reflect.DeepEqual(s.Filter, EmptyFilter) {
			name, filter, err = s.Filter.Filter(message.APMessage)
			if err != nil {
				// The filters take FilterOnFailure into account, so we
				// only warn here.
				log.Warn(Attention("error filtering with %s in step number %d: %s", name, stepNum, err))
			}
			if filter {
				exitStep = stepNum
				break
			}
		}
		if !reflect.DeepEqual(s.Annotate, EmptyAnnotator) {
			message.APMessage = s.Annotate.Annotate(message.APMessage)
		}
		if !reflect.DeepEqual(s.Send, EmptyReceiver) {
			err := s.Send.Send(message.APMessage)
			if err != nil {
				var pending *pendingError
				unsent = unsent || errors.As(err, &pending)
				log.Warn(Attention("error sending to receivers in step number %d: %s", stepNum, err))
			}
		}
	}
	mt := GetAPMessageCommonFieldAsString(message.APMessage, "MessageText")
	ts := GetAPMessageCommonFieldAsInt64(message.APMessage, "UnixTimestamp")
	msgts := time.Unix(ts, 0)
	filterActionDescription := Content(",")
	// Only include filter information in the upcoming log message
	// if the message was filtered
	if name != "" {
		filterActionDescription = Content(" by ") +
			Emphasised(name)
	}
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
		filterAction(filter),
		Content(" in step %d", exitStep),
		filterActionDescription,
		Content(" took "),
		Note("%.2f seconds", time.Since(start).Seconds()),
		Content(" to process and was ingested "),
		Note("%.2f seconds ago", time.Since(msgts).Seconds()))
	return unsent
}

// keepForNextStart leaves a saved message unprocessed, so that the next start
// sends it again, to every receiver. It reports false when that cannot or will
// no longer happen.
func keepForNextStart(message *APMessageQeueueItem) bool {
	if !config.ACARSProcessorSettings.Database.Enabled {
		return false
	}
	var saved any
	var attempts *int
	switch {
	case message.ACARSMessage.ID != 0:
		saved, attempts = &message.ACARSMessage, &message.ACARSMessage.SendAttempts
	case message.VDLM2Message.ID != 0:
		saved, attempts = &message.VDLM2Message, &message.VDLM2Message.SendAttempts
	default:
		return false
	}
	*attempts++
	if *attempts >= maxSendStarts {
		log.Error(Attention("a message could not be sent at %d starts, giving up on it", *attempts))
		updateSaved(saved)
		return false
	}
	log.Warn(Attention("a message could not be sent, trying again at the next start"))
	updateSaved(saved)
	return true
}

// markProcessed records that a saved message has been handled.
func markProcessed(message APMessageQeueueItem) {
	now := time.Now()
	if message.ACARSMessage.ID != 0 {
		message.ACARSMessage.ProcessingFinishedAt = now
		message.ACARSMessage.Processed = true
		updateSaved(&message.ACARSMessage)
	}
	if message.VDLM2Message.ID != 0 {
		message.VDLM2Message.ProcessingFinishedAt = now
		message.VDLM2Message.Processed = true
		updateSaved(&message.VDLM2Message)
	}
}

// updateSaved writes a saved message back, empty and false values too, which
// Updates alone would skip.
func updateSaved(message any) {
	if err := db.Select("*").Updates(message).Error; err != nil {
		log.Error(Attention("unable to update a saved message: %v", err))
	}
}
