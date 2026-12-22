package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A panic on one message must not stop the worker, and the row is marked
// processed so it cannot panic again at every start (R3).
func TestPanicOnOneMessage(t *testing.T) {
	useConfig(t, Config{})
	newTestDB(t)
	queue := make(chan APMessageQeueueItem, 2)
	t.Cleanup(func() { close(queue) })
	for _, text := range []string{"PANIC", "FINE"} {
		m := ACARSMessage{MessageText: text}
		if err := db.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
		queue <- APMessageQeueueItem{ACARSMessage: m}
	}
	startWorkers(queue, func(item APMessageQeueueItem) {
		if item.MessageText == "PANIC" {
			panic("made up")
		}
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
		queue <- APMessageQeueueItem{ACARSMessage: m}
	}
	close(queue)
	var taken []string
	work(queue, func(item APMessageQeueueItem) {
		taken = append(taken, item.MessageText)
		stop() // the send is cancelled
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
		done <- run(ctx, func() error { <-release; return nil })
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
	if err := run(context.Background(), func() error { return failed }); !errors.Is(err, failed) {
		t.Errorf("error = %v", err)
	}
}
