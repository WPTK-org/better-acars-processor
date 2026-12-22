package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync/atomic"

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

// decodeLine reads one line as an *ACARSMessage or a *VDLM2Message.
func decodeLine(line []byte) (any, error) {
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
func (q *messageQueue) save(message any) bool {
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
func ingest(source string, line []byte, q *messageQueue, enqueue func(APMessageQeueueItem)) {
	message, err := decodeLine(line)
	if err != nil {
		skipLine(source, err.Error())
		return
	}
	intake := config.ACARSProcessorSettings.ACARSHub.Intake
	item := APMessageQeueueItem{Raw: line}
	var kind, text string
	switch m := message.(type) {
	case *ACARSMessage:
		if reason := intake.dropReason(m.Kind, m.ASSStatus, m.Label, m.Partial); reason != "" {
			countDropped(source, reason)
			return
		}
		kind, text = "acars", m.MessageText
		item.APMessage = m.Prepare()
		if !q.save(m) {
			return
		}
		item.ACARSMessage = *m
	case *VDLM2Message:
		acars := m.VDL2.AVLC.ACARS
		if reason := intake.dropReason(m.Kind, acars.ReassemblyStatus, acars.Label, m.Partial); reason != "" {
			countDropped(source, reason)
			return
		}
		kind, text = "vdlm2", acars.MessageText
		item.APMessage = m.Prepare()
		if !q.save(m) {
			return
		}
		item.VDLM2Message = *m
	}
	log.Info(Content("new %s message received ending in \"", kind),
		Note(Last20Characters(text)),
		Content("\""))
	log.Debug(Emphasised("new %s message content ", kind),
		Note("(%d already in queue)", len(q.messages)),
		Content(": "),
		Aside("%s", strings.ReplaceAll(string(line), "\t", " ")))
	enqueue(item)
}
