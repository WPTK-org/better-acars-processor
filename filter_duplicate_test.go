package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func dedupe(window int) BuiltinFilter {
	return BuiltinFilter{DuplicateWindowSeconds: window, duplicates: newDuplicateMemory()}
}

// message builds a made-up message. Empty values are left out, as they would be
// by a SelectedFields list.
func message(icao, tail, label, number, text string) APMessage {
	m := APMessage{}
	for key, value := range map[string]string{
		"ICAO": icao, "TailCode": tail, "Label": label, "MessageNumber": number, "MessageText": text,
	} {
		if value != "" {
			m[ACARSProcessorPrefix+key] = value
		}
	}
	return m
}

func TestDuplicateKey(t *testing.T) {
	const text = "FUEL ON BOARD\nREQUEST GATE"
	first := message("ABC123", "N00001", "H1", "M01A", text)
	for name, test := range map[string]struct {
		first, second APMessage
		duplicate     bool
	}{
		"exact repeat":       {first, first, true},
		"other line endings": {first, message("ABC123", "N00001", "H1", "M01A", "FUEL ON BOARD\r\nREQUEST GATE\r\n"), true},
		"other aircraft":     {first, message("ABC124", "N00001", "H1", "M01A", text), false},
		"other label":        {first, message("ABC123", "N00001", "80", "M01A", text), false},
		"other number":       {first, message("ABC123", "N00001", "H1", "M02A", text), false},
		"other text":         {first, message("ABC123", "N00001", "H1", "M01A", "FUEL ON BOARD"), false},
		"ICAO before tail":   {first, message("ABC123", "N00002", "H1", "M01A", text), true},
		"tail without ICAO":  {message("", "N00001", "H1", "M01A", text), message("", "N00001", "H1", "M01A", text), true},
		"other tail":         {message("", "N00001", "H1", "M01A", text), message("", "N00002", "H1", "M01A", text), false},
		"no aircraft":        {message("", "", "SA", "", "MADE UP"), message("", "", "SA", "", "MADE UP"), true},
		"number but no text": {message("", "N00001", "Q0", "S01A", ""), message("", "N00001", "Q0", "S01A", ""), true},
		"no text, no number": {message("ABC123", "", "", "", ""), message("ABC123", "", "", "", ""), false},
	} {
		f := dedupe(60)
		for i, want := range []bool{false, test.duplicate} {
			m := []APMessage{test.first, test.second}[i]
			got, reason, err := f.Filter(nil, m)
			if err != nil || got != want {
				t.Errorf("%s, message %d: filtered = %t (%s, %v), want %t", name, i+1, got, reason, err, want)
			}
		}
	}
}

// A block marked partial must not hide the whole message.
func TestDuplicatePartial(t *testing.T) {
	f := dedupe(60)
	whole := message("ABC123", "", "H1", "M01A", "MADE UP")
	partial := MergeAPMessages(APMessage{ACARSProcessorPrefix + "Partial": true}, whole)
	checkFilters(t, map[string]filterCase{"partial first": {f, partial, false}})
	checkFilters(t, map[string]filterCase{"then the whole message": {f, whole, false}})
	checkFilters(t, map[string]filterCase{"partial again": {f, partial, true}})
}

func TestDuplicateWindow(t *testing.T) {
	f := dedupe(60)
	now := time.Unix(1000, 0)
	f.duplicates.now = func() time.Time { return now }
	m := message("ABC123", "", "H1", "", "MADE UP")
	for _, step := range []struct {
		after int
		want  bool
	}{{0, false}, {30, true}, {29, true}, {1, false}, {59, true}, {120, false}} {
		now = now.Add(time.Duration(step.after) * time.Second)
		if got, reason, err := f.Filter(nil, m); err != nil || got != step.want {
			t.Errorf("at %d: filtered = %t (%s, %v), want %t", now.Unix(), got, reason, err, step.want)
		}
	}
	now = now.Add(time.Hour)
	f.duplicates.seenBefore("another", time.Minute)
	if len(f.duplicates.seen) != 1 {
		t.Errorf("%d keys kept, want the expired ones removed", len(f.duplicates.seen))
	}
}

func TestDuplicateConcurrent(t *testing.T) {
	f := dedupe(60)
	var wg sync.WaitGroup
	var mu sync.Mutex
	passed := 0
	for range 50 {
		wg.Go(func() {
			filtered, _, err := f.Filter(nil, message("ABC123", "", "H1", "", "MADE UP"))
			mu.Lock()
			defer mu.Unlock()
			if err == nil && !filtered {
				passed++
			}
		})
	}
	wg.Wait()
	if passed != 1 {
		t.Errorf("%d copies passed, want 1", passed)
	}
}

// Two steps must not share a memory, or the second would drop everything.
func TestDuplicateMemoryIsPerStep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	yaml := "ACARSProcessorSettings: {}\nSteps:\n" +
		"  - Filter: { Builtin: { DuplicateWindowSeconds: 60 } }\n" +
		"  - Filter: { Builtin: { DuplicateWindowSeconds: 60 } }\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	c := loadConfig(t, path)
	m := message("ABC123", "", "H1", "", "MADE UP")
	for i, step := range c.Steps {
		if _, filtered, err := step.Filter.Filter(nil, m); filtered || err != nil {
			t.Errorf("step %d: filtered = %t, %v", i+1, filtered, err)
		}
	}
}

func TestMaxAge(t *testing.T) {
	at := func(age time.Duration) APMessage {
		return APMessage{ACARSProcessorPrefix + "UnixTimestamp": time.Now().Add(-age).Unix()}
	}
	f := BuiltinFilter{MaxAgeSeconds: 60}
	strict := BuiltinFilter{MaxAgeSeconds: 60, FilterOnFailure: true}
	checkFilters(t, map[string]filterCase{
		"recent":               {f, at(10 * time.Second), false},
		"old":                  {f, at(2 * time.Minute), true},
		"no timestamp":         {f, APMessage{}, false},
		"no timestamp, strict": {strict, APMessage{}, true},
	})
}

func TestNegativeWindowsAreRejected(t *testing.T) {
	for _, option := range []string{"DuplicateWindowSeconds", "MaxAgeSeconds"} {
		c := Config{Steps: []ProcessingStep{{}, {}}}
		b := &c.Steps[1].Filter.Builtin
		if option == "MaxAgeSeconds" {
			b.MaxAgeSeconds = -1
		} else {
			b.DuplicateWindowSeconds = -1
		}
		err := checkOptions(c)
		if err == nil || !strings.Contains(err.Error(), "step 2: "+option) {
			t.Errorf("%s: error = %v", option, err)
		}
	}
	if err := checkOptions(Config{Steps: []ProcessingStep{{}}}); err != nil {
		t.Error(err)
	}
}
