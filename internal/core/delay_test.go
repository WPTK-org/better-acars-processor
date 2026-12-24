package core_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Messages arrive late, in order, and as they were when they were sent.
func TestDelayedSend(t *testing.T) {
	f := testutil.NewFakeServer(t)
	state := core.NewStore()
	t.Cleanup(state.Close)
	step := testutil.DelayedWebhook(f.URL, "50ms")
	start := time.Now()
	for _, text := range []string{"first", "second"} {
		m := core.APMessage{core.ACARSProcessorPrefix + "MessageText": text}
		if err := step.Send(state, core.Delivery{Message: m, Step: 1}); err != nil {
			t.Fatal(err)
		}
		m[core.ACARSProcessorPrefix+"MessageText"] = "changed by a later step"
	}
	for _, want := range []string{"first", "second"} {
		select {
		case r := <-f.Requests:
			if r.Body != want {
				t.Errorf("body = %q, want %q", r.Body, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("not sent")
		}
	}
	if took := time.Since(start); took < 50*time.Millisecond {
		t.Errorf("sent after %s", took)
	}
}

func TestDelayedSendsDropped(t *testing.T) {
	old := core.DelayQueueSize
	core.DelayQueueSize = 1
	t.Cleanup(func() { core.DelayQueueSize = old })
	f := testutil.NewFakeServer(t)
	logs, state := testutil.CaptureLogs(t), core.NewStore()
	step := testutil.DelayedWebhook(f.URL, "1h")
	for range 4 {
		if err := step.Send(state, core.Delivery{Message: testutil.ReceivedMessage(), Step: 1}); err != nil {
			t.Fatal(err)
		}
	}
	state.Close()
	// And one that comes after the stop.
	if err := step.Send(state, core.Delivery{Message: testutil.ReceivedMessage(), Step: 1}); err != nil {
		t.Fatal(err)
	}
	if n := len(f.All()); n != 0 {
		t.Errorf("%d requests, want none", n)
	}
	for _, want := range []string{"already waiting", "delayed messages", "stopping, dropped a delayed message"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("the log lacks %q: %s", want, logs.String())
		}
	}
}

func TestDelayIsChecked(t *testing.T) {
	for delay, ok := range map[string]bool{"": true, "0s": true, "5m": true, "5": false, "-1s": false, "soon": false} {
		err := config.CheckOptions(config.Config{Steps: []config.ProcessingStep{{Send: testutil.DelayedWebhook("http://example.invalid", delay)}}})
		if (err == nil) != ok {
			t.Errorf("%q: %v", delay, err)
		}
	}
}

// The kill switch counts when the message goes out, not when it was queued.
func TestDelayedSendChecksKillSwitch(t *testing.T) {
	f := testutil.NewFakeServer(t)
	testutil.UseConfig(t, config.Config{})
	stop := filepath.Join(t.TempDir(), "stop")
	core.Settings.PublicKillSwitchFile = stop
	step := testutil.DelayedWebhook(f.URL, "1h")
	step.Webhook.Public, step.Webhook.AllowUnredactedPublic = true, true
	before := receivers.KilledSends.Load()
	// The file is there before the delay is over, however slow the machine is.
	synctest.Test(t, func(t *testing.T) {
		state := core.NewStore()
		defer state.Close()
		if err := step.Send(state, core.Delivery{Message: testutil.ReceivedMessage(), Step: 1}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(stop, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Hour)
	})
	if receivers.KilledSends.Load() == before {
		t.Error("not skipped")
	}
	if n := len(f.All()); n != 0 {
		t.Errorf("%d requests, want none", n)
	}
}

// A stop ends the waits of a delayed send, on a retry and on Discord's rate
// limit, and what was not sent is counted, the one in hand too.
// The count of waiting sends includes the one held, and is zero once a stop has
// dropped them.
func TestWaitingDelayedAfterStop(t *testing.T) {
	f := testutil.NewFakeServer(t)
	state := core.NewStore()
	t.Cleanup(state.Close)
	step := testutil.DelayedWebhook(f.URL, "10s")
	for range 2 {
		if err := step.Send(state, core.Delivery{Message: testutil.ReceivedMessage(), Step: 1}); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for state.WaitingDelayed() != 2 {
		if time.Now().After(deadline) {
			t.Fatalf("waiting = %d, want 2", state.WaitingDelayed())
		}
		time.Sleep(5 * time.Millisecond)
	}
	// What the stop says it dropped is what was waiting, the one held included.
	if n := state.CloseDropped(); n != 2 {
		t.Errorf("dropped = %d, want 2", n)
	}
	if n := state.WaitingDelayed(); n != 0 {
		t.Errorf("waiting after the stop = %d, want 0", n)
	}
}

func TestStopEndsDelayedSends(t *testing.T) {
	for name, c := range map[string]struct {
		step   receivers.ReceiverStep
		status int
		header string
	}{
		"retry":   {testutil.DelayedWebhook("", "1ms"), http.StatusTooManyRequests, "Retry-After"},
		"discord": {receivers.ReceiverStep{Discord: receivers.DiscordReceiver{PublicationDelay: core.PublicationDelay{Delay: "1ms"}}}, http.StatusTooManyRequests, "Retry-After"},
		"hanging": {testutil.DelayedWebhook("", "1ms"), 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := testutil.NewFakeServer(t)
			release := make(chan struct{})
			f.Respond = func(w http.ResponseWriter, _ *http.Request) {
				if c.status == 0 {
					<-release
					return
				}
				w.Header().Set(c.header, "20")
				w.WriteHeader(c.status)
			}
			step := c.step
			if step.Webhook.Delay != "" {
				step.Webhook.URL = f.URL
			} else {
				step.Discord.URL = f.URL
			}
			logs, state := testutil.CaptureLogs(t), core.NewStore()
			for range 2 {
				if err := step.Send(state, core.Delivery{Message: testutil.ReceivedMessage(), Step: 1}); err != nil {
					t.Fatal(err)
				}
			}
			<-f.Requests
			if c.status != 0 {
				// The answer is read, and the send waits to try again.
				for deadline := time.Now().Add(5 * time.Second); !strings.Contains(logs.String(), "trying again in"); time.Sleep(5 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("the send does not wait to try again: %s", logs)
					}
				}
			}
			// A send that hangs outlasts the stop: wait for it, or it runs
			// into the next test.
			var queues []*core.DelayQueue
			for _, q := range state.Delays {
				queues = append(queues, q)
			}
			defer func() {
				close(release)
				for _, q := range queues {
					<-q.Done
				}
			}()
			start := time.Now()
			state.Close()
			if took := time.Since(start); c.status != 0 && took > 2*time.Second {
				t.Errorf("the stop took %s", took)
			}
			if !strings.Contains(logs.String(), "dropped 2 delayed messages") {
				t.Errorf("the log lacks the count: %s", logs.String())
			}
		})
	}
}

// A delayed send that may work later is queued again, three tries in all.
func TestDelayedSendIsTriedAgain(t *testing.T) {
	testutil.NoRetryWait(t)
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }
	logs, state := testutil.CaptureLogs(t), core.NewStore()
	start := time.Now()
	if err := testutil.DelayedWebhook(f.URL, "100ms").Send(state, core.Delivery{Message: testutil.ReceivedMessage(), Step: 1}); err != nil {
		t.Fatal(err)
	}
	// Each try makes the request and three retries of it.
	for range core.MaxSendStarts * (len(core.RetryDelays) + 1) {
		select {
		case <-f.Requests:
		case <-time.After(5 * time.Second):
			t.Fatal("not tried again")
		}
	}
	// Every try waits out the delay again.
	if took := time.Since(start); took < core.MaxSendStarts*100*time.Millisecond {
		t.Errorf("tried %d times in %s", core.MaxSendStarts, took)
	}
	time.Sleep(200 * time.Millisecond)
	state.Close()
	if n, want := len(f.All()), core.MaxSendStarts*(len(core.RetryDelays)+1); n != want {
		t.Errorf("%d requests, want %d", n, want)
	}
	if !strings.Contains(logs.String(), "giving up") {
		t.Errorf("giving up was not logged: %s", logs.String())
	}
}

// A panic in a delayed send ended the program. It is a failed send, and the next
// one goes out.
func TestADelayedSendThatPanicsFails(t *testing.T) {
	logs, state := testutil.CaptureLogs(t), core.NewStore()
	t.Cleanup(state.Close)
	sent := make(chan struct{})
	for _, send := range []func(<-chan struct{}) error{
		func(<-chan struct{}) error { panic("made-up fault") },
		func(<-chan struct{}) error { close(sent); return nil },
	} {
		state.Later(core.DelayKey{Step: 1, Block: "Webhook"}, "Webhook", core.DelayedSend{Send: send})
	}
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("not sent")
	}
	if text := logs.String(); !strings.Contains(text, "made-up fault") {
		t.Errorf("the panic was not logged: %s", text)
	}
}
