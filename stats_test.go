package main

import (
	"strings"
	"testing"
)

// resetStats starts the counters over for one test.
func resetStats(t testing.TB) {
	t.Helper()
	reset := func() {
		for _, m := range []interface{ Clear() }{&received.m, &filteredBy.m, &sentTo.m, &sendFailures.m, &wouldSend.m, &droppedMessages.m} {
			m.Clear()
		}
		sources.Clear()
		finished.Store(0)
		panics.Store(0)
		badLines.Store(0)
		queueDrops.Store(0)
		llmRequests.Store(0)
		llmCacheHits.Store(0)
		llmFailures.Store(0)
		llmSkipped.Store(0)
	}
	reset()
	t.Cleanup(reset)
}

func TestStatsCountWhatHappensToMessages(t *testing.T) {
	server := newFakeServer(t)
	useConfig(t, Config{Steps: []ProcessingStep{
		{Filter: FilterStep{Builtin: BuiltinFilter{TailCode: "N00001"}}},
		{Send: ReceiverStep{Webhook: WebHookReceiver{URL: server.URL, PayloadGoTemplate: "x"}}},
	}})
	newTestDB(t)
	resetStats(t)
	q := newMessageQueue(10)
	defer q.state.close()
	p := newPipeline(config.Steps, q.state)
	for _, line := range []string{
		`{"timestamp":1760000000,"label":"H1","tail":"N00001","text":"MADE UP ONE"}`,
		`{"timestamp":1760000001,"label":"H1","tail":"N00002","text":"MADE UP TWO"}`,
		`{"timestamp":1760000002,"label":"Q0","tail":"N00001"}`,
		`not json`,
	} {
		ingest("acars", "", []byte(line), q, func(item APMessageQeueueItem) { p.process(item) })
	}
	if got := received.snapshot()["acars"]; got != 3 {
		t.Errorf("received %d, want 3", got)
	}
	if got := filteredBy.snapshot()[stepModule{1, "BuiltinFilter"}]; got != 1 {
		t.Errorf("filtered %d, want 1", got)
	}
	if got := droppedMessages.snapshot()["label Q0"]; got != 1 {
		t.Errorf("dropped %v", droppedMessages.snapshot())
	}
	if finished.Load() != 1 || badLines.Load() != 1 || sentTo.snapshot()["WebHookReceiver"] != 1 {
		t.Errorf("finished %d, skipped %d, sent %v", finished.Load(), badLines.Load(), sentTo.snapshot())
	}
	if want := "3 received, 1 lines skipped, 1 dropped at intake"; !strings.Contains(statsLine(0), want) {
		t.Errorf("summary %q lacks %q", statsLine(0), want)
	}
}
