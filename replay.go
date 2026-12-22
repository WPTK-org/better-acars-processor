package main

import (
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
)

// filterNow is what the time-based filters take as now. A replay makes it the
// recorded time of the message in hand, so that they act as they would have
// when it arrived.
var filterNow = time.Now

// replay runs the messages saved in the file at path ("-" for standard input)
// through the loaded config, one at a time, with nothing sent or looked up, and
// writes totals to out. It returns the exit code.
func replay(path string, out io.Writer) int {
	var input io.Reader = os.Stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		defer func() { _ = f.Close() }()
		input = f
	}
	// Never the configured database. A disabled one is in memory.
	config.ACARSProcessorSettings.Database.Enabled = false
	err := InitDatabase()
	if err == nil {
		err = migrate()
	}
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "error: unable to open the database:", err)
		return 1
	}
	// shortcut: the history in memory grows with the file; prune it here if
	// very large files are replayed.
	q := newMessageQueue(1)
	defer q.state.close()
	p := newPipeline(config.Steps, q.state)
	p.noSend, p.noAnnotate = true, true
	// A model is only asked in a dry run too: it is sent the message text.
	llm := llmStateOf(q.state)
	llm.off = !dryRun
	p.askModels = dryRun
	llm.report = func(line string) { _, _ = fmt.Fprintln(out, line) }

	recorded := filterNow()
	defer func(old func() time.Time) { filterNow = old }(filterNow)
	filterNow = func() time.Time { return recorded }
	process := func(item APMessageQeueueItem) {
		// A message without a time keeps that of the one before.
		if at := item.Message.summary().at; !at.IsZero() {
			recorded = at
		}
		// The file is read no faster than this processes it.
		item.since = time.Time{}
		recoverProcessing(item, p.process)
		markProcessed(item)
	}
	err = readLines("replay", input, func(line []byte) { ingest("replay", "", line, q, process) })
	writeTotals(out)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "error: unable to read all of the input:", err)
		return 1
	}
	return 0
}

// writeTotals writes what happened to the replayed messages. No message text.
func writeTotals(out io.Writer) {
	line := func(format string, args ...any) { _, _ = fmt.Fprintf(out, format+"\n", args...) }
	asked := dryRun && usesLLM()
	if asked {
		line("Replay: nothing was sent to a receiver. The LLM was asked; nothing else was looked up.")
	} else {
		line("Replay: nothing was sent or looked up.")
		if usesLLM() {
			line("LLM filters and annotators were skipped: add -dry-run to ask the model.")
		}
	}
	var annotators []string
	for i := range config.Steps {
		for _, a := range config.Steps[i].Annotate.modules() {
			ran := asked && a == Annotator(&config.Steps[i].Annotate.LLM)
			if a.Configured() && !ran {
				annotators = append(annotators, fmt.Sprintf("step %d %s", i+1, a.Name()))
			}
		}
	}
	if len(annotators) > 0 {
		line("Annotators were skipped (%s), so filters that need their fields could not check them.", strings.Join(annotators, ", "))
	}
	// Every line ends up in exactly one of these.
	read := badLines.Load() + droppedMessages.total() + filteredBy.total() + finished.Load() + panics.Load()
	line("lines read: %d", read)
	line("skipped: %d", badLines.Load())
	line("dropped at intake: %d", droppedMessages.total())
	dropped := droppedMessages.snapshot()
	for _, reason := range slices.Sorted(maps.Keys(dropped)) {
		line("  %s: %d", reason, dropped[reason])
	}
	line("filtered: %d", filteredBy.total())
	filtered := filteredBy.snapshot()
	for i := range config.Steps {
		for _, f := range config.Steps[i].Filter.modules() {
			if f.Configured() {
				line("  step %d %s: %d", i+1, f.Name(), filtered[stepModule{i + 1, f.Name()}])
			}
		}
	}
	if n := panics.Load(); n > 0 {
		line("crashed while processing: %d", n)
	}
	line("finished all steps: %d", finished.Load())
	if asked {
		line("LLM: %d requests, %d from the cache, %d failed, %d skipped", llmRequests.Load(), llmCacheHits.Load(), llmFailures.Load(), llmSkipped.Load())
	}
	line("would send:")
	would := wouldSend.snapshot()
	for _, receiver := range slices.Sorted(maps.Keys(would)) {
		line("  %s: %d", receiver, would[receiver])
	}
}

// usesLLM tells whether a step asks a model.
func usesLLM() bool {
	for i := range config.Steps {
		if config.Steps[i].Filter.LLM.Configured() || config.Steps[i].Annotate.LLM.Configured() {
			return true
		}
	}
	return false
}
