package main

import "testing"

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
		if item.ACARSMessage.MessageText == "PANIC" {
			panic("made up")
		}
	})
	waitProcessed(t, 2, 0)
}
