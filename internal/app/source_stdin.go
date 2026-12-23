package app

import (
	"io"
	"os"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// Reads messages from standard input
func SubscribeToStandardIn(q *MessageQueue) {
	go ReadStdin(os.Stdin, q)
	log.Debug(core.Aside("launched stdin subscriber"))
}

// ReadStdin reads JSON lines until the input ends. The program keeps running
// so queued messages are still processed.
func ReadStdin(r io.Reader, q *MessageQueue) {
	err := ReadLines(stdinSource, r, func(line []byte) { ingest(stdinSource, "", line, q, q.AddWait, q.Lines.AddUnrecorded) })
	if err != nil {
		log.Error(core.Attention("error reading from stdin: %v", err))
	}
	log.Info(core.Content("end of standard input"))
}
