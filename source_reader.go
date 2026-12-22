package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"time"

	log "github.com/sirupsen/logrus"
)

// The longest line a source may send. Longer lines are skipped.
const maxLineBytes = 1 << 20

// Lines that were skipped because they were too long or could not be read as a
// message.
var badLines atomic.Uint64

func skipLine(source, why string) {
	n := badLines.Add(1)
	log.Error(Attention("skipped a line from %s: %s (%d skipped so far)", source, why, n))
}

// readLines calls handle with every line of r that is not blank, until r ends
// or fails. The line is handle's to keep.
func readLines(source string, r io.Reader, handle func(line []byte)) error {
	reader := bufio.NewReader(r)
	var line []byte
	tooLong := false
	for {
		part, err := reader.ReadSlice('\n')
		if !tooLong {
			line = append(line, part...)
			// The newline does not count.
			if len(bytes.TrimRight(line, "\r\n")) > maxLineBytes {
				tooLong, line = true, nil
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if tooLong {
			skipLine(source, "longer than 1 MiB")
		} else if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			handle(trimmed)
		}
		line, tooLong = nil, false
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// decodeLine reads one line as a message of either kind.
func decodeLine(line []byte) (Message, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(line, &keys); err != nil {
		return nil, err
	}
	if _, ok := keys["vdl2"]; ok {
		m := &VDLM2Message{}
		return m, json.Unmarshal(line, m)
	}
	for _, key := range []string{"timestamp", "label", "text", "tail"} {
		if _, ok := keys[key]; ok {
			m := &ACARSMessage{}
			return m, json.Unmarshal(line, m)
		}
	}
	return nil, errors.New("neither an ACARS nor a VDLM2 message")
}

// save stores a new message. A disabled database is in memory, and is what the
// similarity filter compares against. It reports false once the database is
// closed.
func (q *messageQueue) save(message Message) bool {
	q.gate.RLock()
	defer q.gate.RUnlock()
	if q.closed {
		return false
	}
	if err := db.Create(message).Error; err != nil {
		log.Error(Attention("unable to save a message: %v", err))
	}
	return true
}

// ingest decodes one line and hands the message to enqueue, q.add or q.addWait.
// tag is the SourceTag of an ACARS message.
func ingest(source, tag string, line []byte, q *messageQueue, enqueue func(APMessageQeueueItem)) {
	message, err := decodeLine(line)
	if err != nil {
		skipLine(source, err.Error())
		return
	}
	if acars, ok := message.(*ACARSMessage); ok {
		acars.SourceTag = tag
	} else if _, said := q.untagged.LoadOrStore(source, true); tag != "" && !said {
		log.Warn(Attention("%s sends VDLM2 messages, which get no SourceTag: an additional connection is for ACARS-format JSON", source))
	}
	received.add(source)
	info := message.summary()
	intake := config.ACARSProcessorSettings.ACARSHub.Intake
	if reason := intake.dropReason(info.kind, info.status, info.label, info.text, info.partial); reason != "" {
		countDropped(source, reason)
		return
	}
	if !intake.KeepCPDLCAcknowledgments && message.acknowledgement() {
		countDropped(source, "CPDLC acknowledgement")
		return
	}
	item := newItem(message)
	if config.forwards() {
		*message.row().raw = string(line)
	}
	// The line is the reader's to reuse.
	item.Raw = bytes.Clone(line)
	deliver := func() { q.deliver(info, item, enqueue) }
	if wait := intake.WaitForLongestSeconds; wait > 0 && info.status == "" && info.block != "" {
		q.hold.add(source+"/"+info.block, len(info.text), time.Duration(wait)*time.Second, deliver)
		return
	}
	deliver()
}

// deliver saves a message intake kept and hands it to enqueue.
func (q *messageQueue) deliver(info summary, item APMessageQeueueItem, enqueue func(APMessageQeueueItem)) {
	if !q.save(item.Message) {
		return
	}
	// Set here: a block held for its longest copy has not been waiting for the
	// workers.
	item.since = time.Now()
	log.Info(Content("new %s message received ending in \"", info.source),
		Note(Last20Characters(info.text)),
		Content("\""))
	log.Debug(Emphasised("new %s message content ", info.source),
		Note("(%d already in queue)", len(q.messages)),
		Content(": "),
		Aside("%s", strings.ReplaceAll(string(item.Raw), "\t", " ")))
	enqueue(item)
}
