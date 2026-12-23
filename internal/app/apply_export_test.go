package app

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

// ApplyEvents collects the apply events the Host sends from now on, and returns
// what has come so far when it is called.
func (h *Host) ApplyEvents(t *testing.T) func() []ApplyJob {
	t.Helper()
	client, ok := h.hub.add()
	if !ok {
		t.Fatal("no room for another stream")
	}
	var (
		mu   sync.Mutex
		jobs []ApplyJob
	)
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			select {
			case <-done:
				return
			case ev := <-client.c:
				if ev.name != EventApply {
					continue
				}
				var body struct {
					Apply ApplyJob `json:"apply"`
				}
				if err := json.Unmarshal(ev.data, &body); err == nil {
					mu.Lock()
					jobs = append(jobs, body.Apply)
					mu.Unlock()
				}
			}
		}
	}()
	t.Cleanup(func() {
		close(done)
		<-finished
		h.hub.remove(client)
	})
	return func() []ApplyJob {
		mu.Lock()
		defer mu.Unlock()
		return append([]ApplyJob(nil), jobs...)
	}
}

// Settle waits for the job that runs, if any, and stops the Run it left, so that
// a test that reaches the job routes leaves nothing behind.
func (h *Host) Settle() {
	for deadline := time.Now().Add(10 * time.Second); h.jobs.isBusy(); {
		if time.Now().After(deadline) {
			panic(fmt.Sprintf("the job did not end: %+v", h.jobs.snapshot()))
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.Stop()
}

// LifeDone is closed when the Host's lifetime ends, which Close does.
func (h *Host) LifeDone() <-chan struct{} { return h.lifeCtx.Done() }

// JobBusy tells whether a job runs.
func (h *Host) JobBusy() bool { return h.jobs.isBusy() }

// JobNow is the job as it is, read without the status, which reads the config files.
func (h *Host) JobNow() *ApplyJob { return h.jobs.snapshot() }

// HoldConfigFiles reads the config files, as a request does, until release is called.
func HoldConfigFiles() (release func()) {
	diskLock.RLock()
	return diskLock.RUnlock
}

// SetWriteAtomic replaces the write of the config files, and returns what puts it back.
func SetWriteAtomic(write func(path string, data []byte) error) (restore func()) {
	oldWrite, oldReplace := writeAtomic, replaceFile
	writeAtomic, replaceFile = write, write
	return func() { writeAtomic, replaceFile = oldWrite, oldReplace }
}
