package main

import (
	"io"
	"os"

	log "github.com/sirupsen/logrus"
)

// Reads messages from standard input
func SubscribeToStandardIn(STDINAPMessageQueue chan APMessageQeueueItem) {
	go readStdin(os.Stdin, STDINAPMessageQueue)
	go HandleAPMessageQueue(STDINAPMessageQueue)
	log.Debug(Aside("launched stdin subscriber"))
}

// readStdin reads JSON lines until the input ends. The program keeps running
// so queued messages are still processed.
func readStdin(r io.Reader, queue chan APMessageQeueueItem) {
	err := readLines("stdin", r, func(line []byte) { ingest("stdin", line, queue) })
	if err != nil {
		log.Error(Attention("error reading from stdin: %v", err))
	}
	log.Info(Content("end of standard input"))
}
