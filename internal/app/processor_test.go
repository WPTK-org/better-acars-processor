package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// A panic on one message must not stop the worker, and the row is marked
// processed so it cannot panic again at every start (R3).
func TestPanicOnOneMessage(t *testing.T) {
	useConfig(t, Config{})
	newTestDB(t)
	queue := make(chan APMessageQeueueItem, 2)
	for _, text := range []string{"PANIC", "FINE"} {
		m := ACARSMessage{MessageText: text}
		if err := db.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
		queue <- APMessageQeueueItem{Message: &m}
	}
	runWorkers(t, queue, func(item APMessageQeueueItem) bool {
		if item.Message.summary().text == "PANIC" {
			panic("made up")
		}
		return false
	})
	waitProcessed(t, 2, 0)
}

// A stop fails the sends in flight, so a message being processed then stays
// saved for the next start, and no further message is taken.
func TestShutdownLeavesMessagesUnprocessed(t *testing.T) {
	useConfig(t, Config{})
	newTestDB(t)
	stop := useShutdownContext(t)
	queue := make(chan APMessageQeueueItem, 2)
	for _, text := range []string{"IN FLIGHT", "WAITING"} {
		m := ACARSMessage{MessageText: text}
		if err := db.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
		queue <- APMessageQeueueItem{Message: &m}
	}
	close(queue)
	var taken []string
	work(context.Background(), queue, func(item APMessageQeueueItem) bool {
		taken = append(taken, item.Message.summary().text)
		stop() // the send is cancelled
		return true
	})
	if len(taken) != 1 {
		t.Errorf("took %q, want only the first message", taken)
	}
	var processed int64
	db.Model(&ACARSMessage{}).Where("processed = ?", true).Count(&processed)
	if processed != 0 {
		t.Errorf("%d messages marked processed, want 0", processed)
	}
}

// A stop ends the program even while it is still starting.
func TestRunStopsDuringStartup(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	release := make(chan struct{})
	defer close(release)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, func() (func(), error) { <-release; return nil, nil })
	}()
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for the start")
	}
}

func TestRunReportsAFailedStart(t *testing.T) {
	failed := errors.New("made up")
	if err := run(context.Background(), func() (func(), error) { return nil, failed }); !errors.Is(err, failed) {
		t.Errorf("error = %v", err)
	}
}

// Marking a message writes empty and false values too, records when processing
// started, and a database that refuses the write is logged.
func TestMarkProcessedWritesEveryValue(t *testing.T) {
	useConfig(t, Config{})
	newTestDB(t)
	m := ACARSMessage{MessageText: "made up", Partial: true}
	if err := db.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	queue := make(chan APMessageQeueueItem, 1)
	m.MessageText, m.Partial = "", false
	queue <- APMessageQeueueItem{Message: &m}
	close(queue)
	work(context.Background(), queue, func(APMessageQeueueItem) bool { return false })
	var got ACARSMessage
	if err := db.First(&got, m.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.MessageText != "" || got.Partial || !got.Processed {
		t.Errorf("text %q, partial %t, processed %t", got.MessageText, got.Partial, got.Processed)
	}
	if got.ProcessingStartedAt.IsZero() || got.ProcessingFinishedAt.Before(got.ProcessingStartedAt) {
		t.Errorf("started %s, finished %s", got.ProcessingStartedAt, got.ProcessingFinishedAt)
	}

	logs := captureLogs(t)
	if err := db.Migrator().DropTable(&ACARSMessage{}); err != nil {
		t.Fatal(err)
	}
	markProcessed(APMessageQeueueItem{Message: &m})
	if !strings.Contains(logs.String(), "unable to update") {
		t.Errorf("nothing logged: %q", logs.String())
	}
}

// runWorkers starts the workers and, when the test ends, waits for them to exit,
// so that none is left reading what the next test replaces.
func runWorkers(t *testing.T, queue chan APMessageQeueueItem, process processor) {
	t.Helper()
	running := new(sync.WaitGroup)
	startWorkers(context.Background(), running, queue, process)
	t.Cleanup(func() {
		close(queue)
		running.Wait()
	})
}

// The age in the log is left out for a message without a time.
func TestIngestedAgo(t *testing.T) {
	useConfig(t, Config{})
	now := time.UnixMilli(1750000002750)
	for name, tc := range map[string]struct {
		m    APMessage
		want string
	}{
		"milliseconds": {APMessage{ACARSProcessorPrefix + "UnixTimestampMs": int64(1750000000250)}, " and was ingested 2.50 seconds ago"},
		"seconds only": {APMessage{ACARSProcessorPrefix + "UnixTimestamp": int64(1750000000)}, " and was ingested 2.75 seconds ago"},
		"no time":      {APMessage{ACARSProcessorPrefix + "UnixTimestamp": int64(0)}, ""},
	} {
		if got := ingestedAgo(tc.m, now); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// A message that no filter stopped is not said to have finished in a step after
// the last one.
func TestFinishedMessageLog(t *testing.T) {
	step := ProcessingStep{Filter: FilterStep{Builtin: BuiltinFilter{Labels: []string{"H1"}}}}
	useConfig(t, Config{Steps: []ProcessingStep{step, step}})
	logs := captureLogs(t)
	for label, want := range map[string]string{
		"H1": "finished after all 2 steps",
		"Q0": "filtered in step 1 by BuiltinFilter",
	} {
		logs.Reset()
		newPipeline(config.Steps, newStore()).process(APMessageQeueueItem{APMessage: APMessage{ACARSProcessorPrefix + "Label": label}})
		if got := strings.ReplaceAll(logs.String(), `\"`, `"`); !strings.Contains(got, want) {
			t.Errorf("label %s: log lacks %q: %s", label, want, got)
		}
	}
}
