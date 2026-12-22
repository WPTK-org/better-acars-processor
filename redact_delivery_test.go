package main

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"
)

func TestDryRunShowsTheRedactedText(t *testing.T) {
	useConfig(t, Config{})
	logs := captureLogs(t)
	s := newStore()
	defer s.close()
	p := newPipeline([]ProcessingStep{{Redact: RedactStep{Enabled: true}, Send: delayedWebhook("http://example.invalid", "")}}, s)
	p.noSend = true
	p.process(APMessageQeueueItem{APMessage: (&ACARSMessage{MessageText: "GATE CHANGE FOR N123AB PLEASE ADVISE"}).Prepare()})
	if !strings.Contains(logs.String(), "GATE CHANGE FOR "+redacted+" PLEASE ADVISE") {
		t.Errorf("not logged: %s", logs)
	}
}

// With AllowUnredactedPublic set, a redaction step before a public Forward must
// not stop it sending.
func TestAcknowledgedForwardAfterRedactionStillSends(t *testing.T) {
	useConfig(t, Config{})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	got := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		line, _ := bufio.NewReader(conn).ReadString('\n')
		got <- line
		_ = conn.Close()
	}()
	s := newStore()
	defer s.close()
	steps := []ProcessingStep{{Redact: RedactStep{Enabled: true}, Send: ReceiverStep{Forward: ForwardReceiver{
		Address: listener.Addr().String(), PublicPosting: PublicPosting{Public: true, AllowUnredactedPublic: true},
	}}}}
	newPipeline(steps, s).process(APMessageQeueueItem{APMessage: APMessage{}, Raw: []byte(`{"text":"made up"}`)})
	select {
	case line := <-got:
		if !strings.Contains(line, "made up") {
			t.Errorf("sent %q", line)
		}
	case <-time.After(3 * time.Second):
		t.Error("nothing was sent")
	}
}

// A hash stands for an aircraft in what is sent. It is of no use to a lookup
// service and is not sent to one.
func TestHashedIdentifiersAreNotLookedUp(t *testing.T) {
	service := newFakeServer(t)
	useConfig(t, Config{})
	s := newStore()
	defer s.close()
	message := APMessage{ACARSProcessorPrefix + "TailCode": "N123AB", ACARSProcessorPrefix + "ICAO": "ABC123"}
	steps := []ProcessingStep{
		{Redact: RedactStep{Enabled: true, Identifiers: "hash", Salt: "made-up-salt-16-characters"}},
		{Annotate: AnnotateStep{ADSBProviders: ADSBProvidersAnnotator{Providers: []ADSBProvider{{Name: "adsb.lol", URL: service.URL}}}}},
	}
	newPipeline(steps, s).process(APMessageQeueueItem{APMessage: message})
	for _, request := range service.all() {
		t.Errorf("asked %v", request)
	}
}

// An annotate step after a redacting one does not bring the aircraft back, so
// no later step may look the hash up.
func TestHashedIdentifiersStayUnsentAfterAnnotating(t *testing.T) {
	service := newFakeServer(t)
	out := newFakeServer(t)
	useConfig(t, Config{})
	s := newStore()
	defer s.close()
	message := APMessage{ACARSProcessorPrefix + "TailCode": "N123AB", ACARSProcessorPrefix + "ICAO": "ABC123", ACARSProcessorPrefix + "Label": "H1"}
	label := AnnotateStep{Label: LabelAnnotator{Enabled: true}}
	steps := []ProcessingStep{
		{Redact: RedactStep{Enabled: true, Identifiers: "hash", Salt: "made-up-salt-16-characters"}},
		{Annotate: label, Send: delayedWebhook(out.URL, "")},
		{Annotate: AnnotateStep{ADSBProviders: ADSBProvidersAnnotator{Providers: []ADSBProvider{{Name: "adsb.lol", URL: service.URL}}}}},
	}
	photos := fakePlanespotters(t, 200, onePhoto)
	newPipeline(steps, s).process(APMessageQeueueItem{APMessage: message})
	onlyRequest(t, out)
	for _, request := range service.all() {
		t.Errorf("asked %v", request)
	}
	if len(*photos) != 0 {
		t.Errorf("asked for photos of %v", *photos)
	}
}
