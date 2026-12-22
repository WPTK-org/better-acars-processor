package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func delayedWebhook(url, delay string) ReceiverStep {
	return ReceiverStep{Webhook: WebHookReceiver{URL: url, Method: "POST",
		PublicationDelay:  PublicationDelay{Delay: delay},
		PayloadGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}`}}
}

// Messages arrive late, in order, and as they were when they were sent.
func TestDelayedSend(t *testing.T) {
	f := newFakeServer(t)
	state := newStore()
	t.Cleanup(state.close)
	step := delayedWebhook(f.URL, "50ms")
	start := time.Now()
	for _, text := range []string{"first", "second"} {
		m := APMessage{ACARSProcessorPrefix + "MessageText": text}
		if err := step.Send(state, Delivery{Message: m, Step: 1}); err != nil {
			t.Fatal(err)
		}
		m[ACARSProcessorPrefix+"MessageText"] = "changed by a later step"
	}
	for _, want := range []string{"first", "second"} {
		select {
		case r := <-f.requests:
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
	old := delayQueueSize
	delayQueueSize = 1
	t.Cleanup(func() { delayQueueSize = old })
	f := newFakeServer(t)
	logs, state := captureLogs(t), newStore()
	step := delayedWebhook(f.URL, "1h")
	for range 4 {
		if err := step.Send(state, Delivery{Message: receivedMessage(), Step: 1}); err != nil {
			t.Fatal(err)
		}
	}
	state.close()
	// And one that comes after the stop.
	if err := step.Send(state, Delivery{Message: receivedMessage(), Step: 1}); err != nil {
		t.Fatal(err)
	}
	if n := len(f.all()); n != 0 {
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
		err := checkOptions(Config{Steps: []ProcessingStep{{Send: delayedWebhook("http://example.invalid", delay)}}})
		if (err == nil) != ok {
			t.Errorf("%q: %v", delay, err)
		}
	}
}

// The kill switch counts when the message goes out, not when it was queued.
func TestDelayedSendChecksKillSwitch(t *testing.T) {
	f := newFakeServer(t)
	useConfig(t, Config{})
	state := newStore()
	t.Cleanup(state.close)
	stop := filepath.Join(t.TempDir(), "stop")
	config.ACARSProcessorSettings.PublicKillSwitchFile = stop
	step := delayedWebhook(f.URL, "100ms")
	step.Webhook.Public, step.Webhook.AllowUnredactedPublic = true, true
	before := killedSends.Load()
	if err := step.Send(state, Delivery{Message: receivedMessage(), Step: 1}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stop, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); killedSends.Load() == before; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not skipped")
		}
	}
	if n := len(f.all()); n != 0 {
		t.Errorf("%d requests, want none", n)
	}
}

// A stop ends the waits of a delayed send, on a retry and on Discord's rate
// limit, and what was not sent is counted, the one in hand too.
func TestStopEndsDelayedSends(t *testing.T) {
	for name, c := range map[string]struct {
		step   ReceiverStep
		status int
		header string
	}{
		"retry":   {delayedWebhook("", "1ms"), http.StatusTooManyRequests, "Retry-After"},
		"discord": {ReceiverStep{Discord: DiscordReceiver{PublicationDelay: PublicationDelay{Delay: "1ms"}}}, http.StatusTooManyRequests, "Retry-After"},
		"hanging": {delayedWebhook("", "1ms"), 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeServer(t)
			release := make(chan struct{})
			f.respond = func(w http.ResponseWriter, _ *http.Request) {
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
			logs, state := captureLogs(t), newStore()
			for range 2 {
				if err := step.Send(state, Delivery{Message: receivedMessage(), Step: 1}); err != nil {
					t.Fatal(err)
				}
			}
			<-f.requests
			time.Sleep(100 * time.Millisecond)
			// A send that hangs outlasts the stop: wait for it, or it runs
			// into the next test.
			var queues []*delayQueue
			for _, q := range state.delays {
				queues = append(queues, q)
			}
			defer func() {
				close(release)
				for _, q := range queues {
					<-q.done
				}
			}()
			start := time.Now()
			state.close()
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
	noRetryWait(t)
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }
	logs, state := captureLogs(t), newStore()
	start := time.Now()
	if err := delayedWebhook(f.URL, "100ms").Send(state, Delivery{Message: receivedMessage(), Step: 1}); err != nil {
		t.Fatal(err)
	}
	// Each try makes the request and three retries of it.
	for range maxSendStarts * (len(retryDelays) + 1) {
		select {
		case <-f.requests:
		case <-time.After(5 * time.Second):
			t.Fatal("not tried again")
		}
	}
	// Every try waits out the delay again.
	if took := time.Since(start); took < maxSendStarts*100*time.Millisecond {
		t.Errorf("tried %d times in %s", maxSendStarts, took)
	}
	time.Sleep(200 * time.Millisecond)
	state.close()
	if n, want := len(f.all()), maxSendStarts*(len(retryDelays)+1); n != want {
		t.Errorf("%d requests, want %d", n, want)
	}
	if !strings.Contains(logs.String(), "giving up") {
		t.Errorf("giving up was not logged: %s", logs.String())
	}
}
