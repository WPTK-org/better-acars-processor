package app_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// A panic on one message must not stop the worker, and the row is marked
// processed so it cannot panic again at every start (R3).
func TestPanicOnOneMessage(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	queue := make(chan core.APMessageQeueueItem, 2)
	for _, text := range []string{"PANIC", "FINE"} {
		m := core.ACARSMessage{MessageText: text}
		if err := core.DB.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
		queue <- core.APMessageQeueueItem{Message: &m}
	}
	runWorkers(t, queue, func(item core.APMessageQeueueItem) bool {
		if item.Message.Summary().Text == "PANIC" {
			panic("made up")
		}
		return false
	})
	waitProcessed(t, 2, 0)
}

// A stop fails the sends in flight, so a message being processed then stays
// saved for the next start, and no further message is taken.
func TestShutdownLeavesMessagesUnprocessed(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	stop := testutil.UseShutdownContext(t)
	queue := make(chan core.APMessageQeueueItem, 2)
	for _, text := range []string{"IN FLIGHT", "WAITING"} {
		m := core.ACARSMessage{MessageText: text}
		if err := core.DB.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
		queue <- core.APMessageQeueueItem{Message: &m}
	}
	close(queue)
	var taken []string
	app.Work(context.Background(), queue, func(item core.APMessageQeueueItem) bool {
		taken = append(taken, item.Message.Summary().Text)
		stop() // the send is cancelled
		return true
	})
	if len(taken) != 1 {
		t.Errorf("took %q, want only the first message", taken)
	}
	var processed int64
	core.DB.Model(&core.ACARSMessage{}).Where("processed = ?", true).Count(&processed)
	if processed != 0 {
		t.Errorf("%d messages marked processed, want 0", processed)
	}
}

// A stop that comes while the start is still going waits for it, then shuts
// down what it started, so nothing runs on after Run has returned.
func TestRunShutsDownSlowStart(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	release := make(chan struct{})
	var shutDown atomic.Bool
	done := make(chan error, 1)
	go func() {
		done <- app.Run(ctx, func() (func(), error) {
			<-release
			return func() { shutDown.Store(true) }, nil
		})
	}()
	stop()
	select {
	case err := <-done:
		t.Fatalf("Run returned while the start was still going: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the start finished")
	}
	if !shutDown.Load() {
		t.Error("what the start started was not shut down before Run returned")
	}
}

// A start that returns the cancel error because of the stop is a clean stop.
func TestRunStopDuringStartIsClean(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- app.Run(ctx, func() (func(), error) {
			<-release
			return nil, ctx.Err()
		})
	}()
	stop()
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return")
	}
}

func TestRunReportsAFailedStart(t *testing.T) {
	failed := errors.New("made up")
	if err := app.Run(context.Background(), func() (func(), error) { return nil, failed }); !errors.Is(err, failed) {
		t.Errorf("error = %v", err)
	}
}

// Marking a message writes empty and false values too, records when processing
// started, and a database that refuses the write is logged.
func TestMarkProcessedWritesEveryValue(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	testutil.NewTestDB(t)
	m := core.ACARSMessage{MessageText: "made up", Partial: true}
	if err := core.DB.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	queue := make(chan core.APMessageQeueueItem, 1)
	m.MessageText, m.Partial = "", false
	queue <- core.APMessageQeueueItem{Message: &m}
	close(queue)
	app.Work(context.Background(), queue, func(core.APMessageQeueueItem) bool { return false })
	var got core.ACARSMessage
	if err := core.DB.First(&got, m.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.MessageText != "" || got.Partial || !got.Processed {
		t.Errorf("text %q, partial %t, processed %t", got.MessageText, got.Partial, got.Processed)
	}
	if got.ProcessingStartedAt.IsZero() || got.ProcessingFinishedAt.Before(got.ProcessingStartedAt) {
		t.Errorf("started %s, finished %s", got.ProcessingStartedAt, got.ProcessingFinishedAt)
	}

	logs := testutil.CaptureLogs(t)
	if err := core.DB.Migrator().DropTable(&core.ACARSMessage{}); err != nil {
		t.Fatal(err)
	}
	app.MarkProcessed(core.APMessageQeueueItem{Message: &m})
	if !strings.Contains(logs.String(), "unable to update") {
		t.Errorf("nothing logged: %q", logs.String())
	}
}

// runWorkers starts the workers and, when the test ends, waits for them to exit,
// so that none is left reading what the next test replaces.
func runWorkers(t *testing.T, queue chan core.APMessageQeueueItem, process app.Processor) {
	t.Helper()
	running := new(sync.WaitGroup)
	app.StartWorkers(context.Background(), running, queue, process)
	t.Cleanup(func() {
		close(queue)
		running.Wait()
	})
}

// The age in the log is left out for a message without a time.
func TestIngestedAgo(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	now := time.UnixMilli(1750000002750)
	for name, tc := range map[string]struct {
		m    core.APMessage
		want string
	}{
		"milliseconds": {core.APMessage{core.ACARSProcessorPrefix + "UnixTimestampMs": int64(1750000000250)}, " and was ingested 2.50 seconds ago"},
		"seconds only": {core.APMessage{core.ACARSProcessorPrefix + "UnixTimestamp": int64(1750000000)}, " and was ingested 2.75 seconds ago"},
		"no time":      {core.APMessage{core.ACARSProcessorPrefix + "UnixTimestamp": int64(0)}, ""},
	} {
		if got := core.IngestedAgo(tc.m, now); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// A message that no filter stopped is not said to have finished in a step after
// the last one.
func TestFinishedMessageLog(t *testing.T) {
	step := config.ProcessingStep{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{Labels: []string{"H1"}}}}
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{step, step}})
	logs := testutil.CaptureLogs(t)
	for label, want := range map[string]string{
		"H1": "finished after all 2 steps",
		"Q0": "filtered in step 1 by BuiltinFilter",
	} {
		logs.Reset()
		app.NewPipeline(config.Active.Steps, core.NewStore()).Process(core.APMessageQeueueItem{APMessage: core.APMessage{core.ACARSProcessorPrefix + "Label": label}})
		if got := strings.ReplaceAll(logs.String(), `\"`, `"`); !strings.Contains(got, want) {
			t.Errorf("label %s: log lacks %q: %s", label, want, got)
		}
	}
}
