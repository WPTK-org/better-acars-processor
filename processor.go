package main

import (
	"reflect"
	"runtime/debug"
	"time"

	"github.com/fatih/color"
	log "github.com/sirupsen/logrus"
)

var (
	formatFilterAction = map[bool]string{
		true:  Custom(color.New(color.FgYellow), "filtered"),
		false: Custom(color.New(color.FgCyan), "finished"),
	}
	EmptyFilter    = FilterStep{}
	EmptyAnnotator = AnnotateStep{}
	EmptyReceiver  = ReceiverStep{}
)

// Reads ACARS-Processor messages, filters annotates and
// sends off to configured receivers
func HandleAPMessageQueue(apm chan APMessageQeueueItem) {
	startWorkers(apm, processMessage)
}

// startWorkers runs the workers, which call process with each queued message.
func startWorkers(apm chan APMessageQeueueItem, process func(APMessageQeueueItem)) {
	workerCount := config.ACARSProcessorSettings.ACARSHub.MaxConcurrentRequests
	if workerCount <= 0 {
		workerCount = 1 // fallback safety
	}

	// Start workers (they run forever, waiting for channel messages)
	for i := 0; i < workerCount; i++ {
		go work(apm, process)
	}
}

// work is one worker.
func work(apm chan APMessageQeueueItem, process func(APMessageQeueueItem)) {
	for message := range apm {
		if shutdownContext.Err() != nil {
			return
		}
		recoverProcessing(message, process)
		// A stop cancels the sends, so leave the message for the next start.
		if shutdownContext.Err() != nil {
			return
		}
		// Also after a panic, so the message is not tried again at every start.
		markProcessed(message)
	}
}

// recoverProcessing keeps a panic on one message from ending the program.
func recoverProcessing(message APMessageQeueueItem, process func(APMessageQeueueItem)) {
	defer func() {
		if r := recover(); r != nil {
			log.Error(Attention("panic while processing a message, skipping it: %v\n%s", r, debug.Stack()))
		}
	}()
	process(message)
}

// processMessage runs one message through the steps.
func processMessage(message APMessageQeueueItem) {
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
		formatFilterAction[filter],
		Content(" in step %d", exitStep),
		filterActionDescription,
		Content(" took "),
		Note("%.2f seconds", time.Since(start).Seconds()),
		Content(" to process and was ingested "),
		Note("%.2f seconds ago", time.Since(msgts).Seconds()))
}

// markProcessed records that a saved message has been handled.
func markProcessed(message APMessageQeueueItem) {
	if message.ACARSMessage.ID != 0 {
		message.ACARSMessage.ProcessingFinishedAt = time.Now()
		message.ACARSMessage.Processed = true
		db.Updates(&message.ACARSMessage)
	}
	if message.VDLM2Message.ID != 0 {
		message.VDLM2Message.ProcessingFinishedAt = time.Now()
		message.VDLM2Message.Processed = true
		db.Updates(&message.VDLM2Message)
	}
}
