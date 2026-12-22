package receivers_test

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestDryRunShowsTheRedactedText(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	logs := testutil.CaptureLogs(t)
	s := core.NewStore()
	defer s.Close()
	p := app.NewPipeline([]config.ProcessingStep{{Redact: receivers.RedactStep{Enabled: true}, Send: testutil.DelayedWebhook("http://example.invalid", "")}}, s)
	p.NoSend = true
	p.Process(core.APMessageQeueueItem{APMessage: (&core.ACARSMessage{MessageText: "GATE CHANGE FOR N123AB PLEASE ADVISE"}).Prepare()})
	if !strings.Contains(logs.String(), "GATE CHANGE FOR "+receivers.Redacted+" PLEASE ADVISE") {
		t.Errorf("not logged: %s", logs)
	}
}

// With AllowUnredactedPublic set, a redaction step before a public Forward must
// not stop it sending.
func TestAcknowledgedForwardAfterRedactionStillSends(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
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
	s := core.NewStore()
	defer s.Close()
	steps := []config.ProcessingStep{{Redact: receivers.RedactStep{Enabled: true}, Send: receivers.ReceiverStep{Forward: receivers.ForwardReceiver{
		Address: listener.Addr().String(), PublicPosting: core.PublicPosting{Public: true, AllowUnredactedPublic: true},
	}}}}
	app.NewPipeline(steps, s).Process(core.APMessageQeueueItem{APMessage: core.APMessage{}, Raw: []byte(`{"text":"made up"}`)})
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
	service := testutil.NewFakeServer(t)
	testutil.UseConfig(t, config.Config{})
	s := core.NewStore()
	defer s.Close()
	message := core.APMessage{core.ACARSProcessorPrefix + "TailCode": "N123AB", core.ACARSProcessorPrefix + "ICAO": "ABC123"}
	steps := []config.ProcessingStep{
		{Redact: receivers.RedactStep{Enabled: true, Identifiers: "hash", Salt: "made-up-salt-16-characters"}},
		{Annotate: annotators.AnnotateStep{ADSBProviders: annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{{Name: "adsb.lol", URL: service.URL}}}}},
	}
	app.NewPipeline(steps, s).Process(core.APMessageQeueueItem{APMessage: message})
	for _, request := range service.All() {
		t.Errorf("asked %v", request)
	}
}

// An annotate step after a redacting one does not bring the aircraft back, so
// no later step may look the hash up.
func TestHashedIdentifiersStayUnsentAfterAnnotating(t *testing.T) {
	service := testutil.NewFakeServer(t)
	out := testutil.NewFakeServer(t)
	testutil.UseConfig(t, config.Config{})
	s := core.NewStore()
	defer s.Close()
	message := core.APMessage{core.ACARSProcessorPrefix + "TailCode": "N123AB", core.ACARSProcessorPrefix + "ICAO": "ABC123", core.ACARSProcessorPrefix + "Label": "H1"}
	label := annotators.AnnotateStep{Label: annotators.LabelAnnotator{Enabled: true}}
	steps := []config.ProcessingStep{
		{Redact: receivers.RedactStep{Enabled: true, Identifiers: "hash", Salt: "made-up-salt-16-characters"}},
		{Annotate: label, Send: testutil.DelayedWebhook(out.URL, "")},
		{Annotate: annotators.AnnotateStep{ADSBProviders: annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{{Name: "adsb.lol", URL: service.URL}}}}},
	}
	photos := testutil.FakePlanespotters(t, 200, testutil.OnePhoto)
	app.NewPipeline(steps, s).Process(core.APMessageQeueueItem{APMessage: message})
	testutil.OnlyRequest(t, out)
	for _, request := range service.All() {
		t.Errorf("asked %v", request)
	}
	if len(*photos) != 0 {
		t.Errorf("asked for photos of %v", *photos)
	}
}
