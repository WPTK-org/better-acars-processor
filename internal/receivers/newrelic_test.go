package main

import (
	"strings"
	"testing"
)

// Each step's events go with its own key.
func TestNewRelicUsesEachKey(t *testing.T) {
	f := newFakeServer(t)
	useNewRelicAt(t, f.URL)
	for _, key := range []string{"made-up-first", "made-up-second", "made-up-first"} {
		if err := send(NewRelicReceiver{APIKey: key}, newStore(), receivedMessage()); err != nil {
			t.Fatal(err)
		}
	}
	var keys []string
	for _, r := range f.all() {
		keys = append(keys, r.Header.Get("Api-Key"))
	}
	if got := strings.Join(keys, " "); got != "made-up-first made-up-second made-up-first" {
		t.Errorf("keys = %s", got)
	}
}

func TestNewRelicWithoutKey(t *testing.T) {
	err := send(NewRelicReceiver{}, newStore(), receivedMessage())
	if err == nil || strings.Contains(err.Error(), "%!") {
		t.Errorf("error = %v", err)
	}
}
