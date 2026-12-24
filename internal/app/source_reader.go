package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// The longest line a source may send. Longer lines are skipped.
const MaxLineBytes = 64 << 10

// lineTooLong is why a line past that is skipped.
var lineTooLong = fmt.Sprintf("longer than %d KiB", MaxLineBytes>>10)

// Lines that were skipped because they were too long or could not be read as a
// message.
var BadLines atomic.Uint64

func skipLine(source, why string) {
	countSkipped(source, "skipped line", why)
}

// countSkipped counts a skipped line, and logs it if it is time to log one of
// that kind again.
func countSkipped(source, kind, why string) {
	n := BadLines.Add(1)
	if _, say := seen.another(source + " " + kind); say {
		log.Error(core.Attention("skipped a line from %s: %s (%d skipped so far)", source, why, n))
	}
}

// recoverLine is deferred where a line is read. A panic on it must not end the
// program: a line that comes again after every start would end it each time.
func recoverLine(source string) {
	if r := recover(); r != nil {
		countSkipped(source, "panic", fmt.Sprintf("panic: %v\n%s", r, debug.Stack()))
	}
}

// ReadLines calls handle with every line of r that is not blank, until r ends
// or fails. The line is handle's to keep.
func ReadLines(source string, r io.Reader, handle func(line []byte)) error {
	reader := bufio.NewReader(r)
	var line []byte
	tooLong := false
	for {
		part, err := reader.ReadSlice('\n')
		if !tooLong {
			line = append(line, part...)
			// With its line ending, which does not count.
			if len(line) > MaxLineBytes+len("\r\n") {
				tooLong, line = true, nil
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if trimmed := bytes.TrimSpace(line); tooLong || len(trimmed) > MaxLineBytes {
			skipLine(source, lineTooLong)
		} else if len(trimmed) > 0 {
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

// DecodeLine reads one line as a message of either kind.
func DecodeLine(line []byte) (core.Message, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(line, &keys); err != nil {
		return nil, err
	}
	if _, ok := keys["vdl2"]; ok {
		m := &core.VDLM2Message{}
		return m, json.Unmarshal(line, m)
	}
	for _, key := range []string{"timestamp", "label", "text", "tail"} {
		if _, ok := keys[key]; ok {
			m := &core.ACARSMessage{}
			return m, json.Unmarshal(line, m)
		}
	}
	return nil, errors.New("neither an ACARS nor a VDLM2 message")
}

// Save stores a new message. Of a disabled database only the similarity filter
// reads messages back, so without that filter it stores none. It reports false
// once the database is closed.
func (q *MessageQueue) Save(message core.Message) bool {
	q.gate.RLock()
	defer q.gate.RUnlock()
	if q.closed {
		return false
	}
	var err error
	if core.Settings.Database.Enabled || similarityHistory() > 0 {
		err = core.DB.Create(message).Error
		databaseWrote(err)
	}
	if err != nil {
		DatabaseFailures.Add(1)
		log.Error(core.Attention("unable to save a message: %v", err))
		// On a full disk the insert works and its commit fails, which leaves the
		// message with a number that the next one saved gets.
		*message.Row().ID = 0
	}
	// Positions are in it too, also when no message is.
	if core.InMemory(core.Settings.Database) && (err != nil || q.taken.Add(1)%historyEvery == 0) {
		q.boundMemory()
	}
	return true
}

// Ingest decodes one line and hands the message to enqueue, q.add or q.addWait.
// tag is the SourceTag of an ACARS message.
func Ingest(source, tag string, line []byte, q *MessageQueue, enqueue func(core.APMessageQeueueItem)) {
	ingest(source, tag, line, q, enqueue, q.Lines.Add)
}

// ingest is Ingest with the way the line is kept: Lines.Add, or AddUnrecorded
// for standard input.
func ingest(source, tag string, line []byte, q *MessageQueue, enqueue func(core.APMessageQeueueItem), keep func(source, tag string, line []byte) int64) {
	// Before anything can drop it: the recording is of what was received.
	_ = ingestAt(keep(source, tag, line), source, tag, line, q, enqueue)
}

// ingestAt is ingest for a line that has its number already. A replay of
// recorded lines gives each the number it was recorded under. It reports whether
// the line went to the hold, which waits for the longest copy of its block: only
// such a line can still be delivered after this returns.
func ingestAt(seq int64, source, tag string, line []byte, q *MessageQueue, enqueue func(core.APMessageQeueueItem)) (held bool) {
	defer recoverLine(source)
	message, err := DecodeLine(line)
	if err != nil {
		skipLine(source, err.Error())
		return false
	}
	if acars, ok := message.(*core.ACARSMessage); ok {
		acars.SourceTag = tag
	} else if _, said := q.untagged.LoadOrStore(source, true); tag != "" && !said {
		log.Warn(core.Attention("%s sends VDLM2 messages, which get no SourceTag: an additional connection is for ACARS-format JSON", source))
	}
	Received.Add(source)
	info := message.Summary()
	intake := core.Settings.ACARSHub.Intake
	if reason := intake.DropReason(info.Kind, info.Status, info.Label, info.Text, info.Partial); reason != "" {
		countDropped(source, reason)
		return false
	}
	if !intake.KeepCPDLCAcknowledgments && message.Acknowledgement() {
		countDropped(source, "CPDLC acknowledgement")
		return false
	}
	item := core.NewItem(message)
	item.Trace.Seq = seq
	// It is read back only with a message that waited in an enabled database.
	if core.Settings.Database.Enabled && config.Active.Forwards() {
		*message.Row().Raw = string(line)
	}
	// The line is the reader's to reuse.
	item.Raw = bytes.Clone(line)
	// A held block is delivered by its timer or by a flush.
	deliver := func() {
		defer recoverLine(source)
		q.deliver(source, info, item, enqueue)
	}
	if wait := intake.WaitForLongestSeconds; wait > 0 && info.NoStatus && info.Block != "" {
		q.Hold.Add(source+"/"+info.Block, len(info.Text), time.Duration(wait)*time.Second, deliver)
		return true
	}
	deliver()
	return false
}

// deliver saves a message intake kept and hands it to enqueue.
func (q *MessageQueue) deliver(source string, info core.Summary, item core.APMessageQeueueItem, enqueue func(core.APMessageQeueueItem)) {
	if !q.Save(item.Message) {
		countDropped(source, "arrived after the database was closed")
		return
	}
	item.SavedIn = q.database
	// Set here: a block held for its longest copy has not been waiting for the
	// workers.
	item.Since = time.Now()
	log.Info(core.Content("new %s message received ending in \"", info.Source),
		core.Note(core.Last20Characters(info.Text)),
		core.Content("\""))
	if log.IsLevelEnabled(log.DebugLevel) {
		log.Debug(core.Emphasised("new %s message content ", info.Source),
			core.Note("(%d already in queue)", len(q.Messages)),
			core.Content(": "),
			core.Aside("%s", strings.ReplaceAll(string(item.Raw), "\t", " ")))
	}
	enqueue(item)
}
