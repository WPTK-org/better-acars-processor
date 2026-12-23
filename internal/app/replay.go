package app

import (
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// Replay runs the messages saved in the file at path ("-" for standard input)
// through the loaded config, one at a time, with nothing sent or looked up, and
// writes totals to out. It returns the exit code.
func Replay(path string, out io.Writer) int {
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
	core.Settings.Database.Enabled = false
	err := core.InitDatabase()
	if err == nil {
		err = Migrate()
	}
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "error: unable to open the database:", err)
		return 1
	}
	// shortcut: the history in memory grows with the file; prune it here if
	// very large files are replayed.
	q := NewMessageQueue(1)
	defer q.State.Close()
	p := NewPipeline(config.Active.Steps, q.State)
	p.NoSend, p.noAnnotate = true, true
	// A model is only asked in a dry run too: it is sent the message text.
	llm := core.LLMStateOf(q.State)
	llm.Off = !core.DryRun
	p.askModels = core.DryRun
	llm.Report = func(line string) { _, _ = fmt.Fprintln(out, line) }

	recorded := core.FilterNow()
	defer func(old func() time.Time) { core.FilterNow = old }(core.FilterNow)
	core.FilterNow = func() time.Time { return recorded }
	process := func(item core.APMessageQeueueItem) {
		// A message without a time keeps that of the one before.
		if at := item.Message.Summary().At; !at.IsZero() {
			recorded = at
		}
		// The file is read no faster than this processes it.
		item.Since = time.Time{}
		recoverProcessing(item, p.Process)
		MarkProcessed(item)
	}
	err = ReadLines("replay", input, func(line []byte) { Ingest("replay", "", line, q, process) })
	// A block that waits for its longest copy has no clock to wait for here.
	q.Hold.Flush()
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
	asked := core.DryRun && usesLLM()
	if asked {
		line("Replay: nothing was sent to a receiver. The LLM was asked; nothing else was looked up.")
	} else {
		line("Replay: nothing was sent or looked up.")
		if usesLLM() {
			line("LLM filters and annotators were skipped: add -dry-run to ask the model.")
		}
	}
	var annotators []string
	for i := range config.Active.Steps {
		for _, a := range config.Active.Steps[i].Annotate.Modules() {
			ran := asked && a == core.Annotator(&config.Active.Steps[i].Annotate.LLM)
			if a.Configured() && !ran {
				annotators = append(annotators, fmt.Sprintf("step %d %s", i+1, a.Name()))
			}
		}
	}
	if len(annotators) > 0 {
		line("Annotators were skipped (%s), so filters that need their fields could not check them.", strings.Join(annotators, ", "))
	}
	// Every line ends up in exactly one of these.
	read := BadLines.Load() + DroppedMessages.Total() + FilteredBy.Total() + Finished.Load() + Panics.Load()
	line("lines read: %d", read)
	line("skipped: %d", BadLines.Load())
	line("dropped at intake: %d", DroppedMessages.Total())
	dropped := DroppedMessages.Snapshot()
	for _, reason := range slices.Sorted(maps.Keys(dropped)) {
		line("  %s: %d", reason, dropped[reason])
	}
	line("filtered: %d", FilteredBy.Total())
	filtered := FilteredBy.Snapshot()
	for i := range config.Active.Steps {
		for _, f := range config.Active.Steps[i].Filter.Modules() {
			if f.Configured() {
				line("  step %d %s: %d", i+1, f.Name(), filtered[StepModule{i + 1, f.Name()}])
			}
		}
	}
	if n := Panics.Load(); n > 0 {
		line("crashed while processing: %d", n)
	}
	line("finished all steps: %d", Finished.Load())
	if asked {
		line("LLM: %d requests, %d from the cache, %d failed, %d skipped", core.LLMRequests.Load(), core.LLMCacheHits.Load(), core.LLMFailures.Load(), core.LLMSkipped.Load())
	}
	line("would send:")
	would := WouldSend.Snapshot()
	for _, receiver := range slices.Sorted(maps.Keys(would)) {
		line("  %s: %d", receiver, would[receiver])
	}
}

// usesLLM tells whether a step asks a model.
func usesLLM() bool {
	for i := range config.Active.Steps {
		if config.Active.Steps[i].Filter.LLM.Configured() || config.Active.Steps[i].Annotate.LLM.Configured() {
			return true
		}
	}
	return false
}
