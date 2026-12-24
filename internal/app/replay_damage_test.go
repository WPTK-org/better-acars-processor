package app_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// What is damaged in a sidecar is left out. The rest of it is used, and every line
// of the recording is replayed.
func TestReplayWithADamagedSidecar(t *testing.T) {
	hash := tarHash(t, distanceConfig)
	// 25 nm is too far for the config, 3 nm is not.
	entry := func(seq int, nm float64) string {
		return fmt.Sprintf(`{"seq":%d,"by":%s}`+"\n", seq, tarAnnotation(hash, nm))
	}
	first, rest := entry(1, 25), entry(2, 3)+entry(3, 25)
	for name, tc := range map[string]struct {
		sidecar             string
		filtered, unchecked int
	}{
		"whole":                 {first + rest, 2, 0},
		"empty":                 {"", 0, 3},
		"not JSON":              {first + "MADE UP\n" + rest, 2, 0},
		"blank lines":           {first + "\n\r\n  \n" + rest, 2, 0},
		"bytes of nothing":      {first + strings.Repeat("\x00\xff", 5000) + "\n" + rest, 2, 0},
		"half a line":           {first + first[:len(first)/2] + "\n" + rest, 2, 0},
		"an array":              {first + "[1,2]\n" + rest, 2, 0},
		"numbers of no line":    {first + entry(0, 3) + entry(-1, 3) + rest, 2, 0},
		"a number as text":      {first + strings.Replace(entry(1, 3), `"seq":1`, `"seq":"1"`, 1) + rest, 2, 0},
		"a number too large":    {first + strings.Replace(entry(1, 3), `"seq":1`, `"seq":1e40`, 1) + rest, 2, 0},
		"no annotations":        {first + `{"seq":1,"by":{}}` + "\n" + `{"seq":2,"by":null}` + "\n" + rest, 2, 0},
		"annotations as a list": {first + `{"seq":1,"by":[]}` + "\n" + rest, 2, 0},
		"a distance as text":    {first + strings.ReplaceAll(entry(2, 3), "Nm\":3", "Nm\":\"near\"") + entry(3, 25), 2, 1},
		"cut off":               {first + strings.TrimSuffix(rest, "\n"), 1, 1},
		// What follows a line that is too long is not looked for.
		"a line too long": {first + strings.Repeat("x", 5<<20) + "\n" + rest, 1, 2},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReplayEnv(t, distanceConfig, nil)
			writeRecording(t, r.e.dir, 1, []string{replayLine(1, "ABCDEFGHIJ"), replayLine(2, "ABCDEFGHIJ"), replayLine(3, "ABCDEFGHIJ")}, nil)
			if err := os.WriteFile(filepath.Join(r.e.dir, "recording", "ann-000000000001.jsonl"), []byte(tc.sidecar), 0o600); err != nil {
				t.Fatal(err)
			}
			job, result := r.replay(`{"range":"all"}`)
			if job["state"] != "done" {
				t.Fatalf("job: %v", job)
			}
			running := totalsOf(t, result, "running")
			unchecked, _ := running["notChecked"].(map[string]any)
			if number(running["read"]) != 3 || number(running["filteredTotal"]) != tc.filtered || number(unchecked["s2"]) != tc.unchecked {
				t.Errorf("read %v, filtered %v, not checked %v, want 3, %d and %d", running["read"], running["filteredTotal"], unchecked, tc.filtered, tc.unchecked)
			}
		})
	}
}

// What a helper says is shown only when it could be true of the lines it was sent.
// Anything else ends the replay, and is in no answer.
func TestReplayChildThatSaysWhatCannotBe(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	const none = "the replay helper ended without an answer"
	row := func(fields string) string { return `{"row":{` + fields + `}}` + "\n" }
	totals := func(fields string) string { return `{"totals":{` + fields + `}}` + "\n" }
	good := row(`"id":"r1","seq":1,"outcome":{"state":"done"},"trace":[]`)
	names := func(n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, `,"name %d":0`, i)
		}
		return "{" + strings.TrimPrefix(b.String(), ",") + "}"
	}
	for name, tc := range map[string]struct{ says, want string }{
		"all is well": {good + totals(`"read":6,"finished":6,"filtered":{"s1":6},"notChecked":{"s2":6},"annotatorSkipped":["s3"],"wouldSend":{"a":6},"intake":[{"reason":"a","count":6}],"seconds":1`), ""},

		"a row of line 0":            {row(`"id":"r1","seq":0`), none},
		"a row with another id":      {row(`"id":"MADE UP","seq":1`), none},
		"a row with no id":           {row(`"seq":1`), none},
		"a row with a long trace":    {row(`"id":"r1","seq":1,"trace":[{}` + strings.Repeat(",{}", 5000) + `]`), none},
		"a row with an unknown name": {row(`"id":"r1","seq":1,"MADE UP":1`), none},
		"more rows than lines":       {strings.Repeat(`{"seen":1}`+"\n", 7) + totals(""), none},
		"a line of no number":        {`{"seen":0}` + "\n", none},
		"two values on a line":       {`{"seen":1}{"seen":2}` + "\n", none},
		"a value of nothing":         {"{}\n", none},
		"half a line":                {good + `{"totals":{`, none},
		"rows and no totals":         {good, none},

		"a step that is not there":              {totals(`"filtered":{"s9":1}`), none},
		"an unchecked step that is not there":   {totals(`"notChecked":{"s9":1}`), none},
		"a skipped step that is not there":      {totals(`"annotatorSkipped":["s9"]`), none},
		"more skipped steps than there are":     {totals(`"annotatorSkipped":["s1","s1","s1","s1"]`), none},
		"more filtered by a step than lines":    {totals(`"filtered":{"s1":7}`), none},
		"more dropped at intake than lines":     {totals(`"intake":[{"reason":"a","count":7}]`), none},
		"far more dropped at intake than lines": {totals(`"intake":[{"reason":"a","count":18446744073709551615}]`), none},
		"a reason that is too long":             {totals(`"intake":[{"reason":"` + strings.Repeat("a", 201) + `","count":1}]`), none},
		"a receiver's name that is too long":    {totals(`"wouldSend":{"` + strings.Repeat("a", 201) + `":1}`), none},
		"more sent than lines":                  {totals(`"wouldSend":{"a":7}`), none},
		"too many receivers":                    {totals(`"wouldSend":` + names(1001)), none},
		"a time before the start":               {totals(`"seconds":-1`), none},
		"a count as text":                       {totals(`"read":"MADE UP"`), none},

		"a header it cannot read": {`{"failed":"header"}` + "\n", "the replay helper could not read what it was sent"},
		"lines it cannot read":    {`{"failed":"input"}` + "\n", "the replay helper could not read what it was sent"},
		"a start that fails":      {`{"failed":"start"}` + "\n", "the replay helper could not start"},
		"a reason of its own":     {`{"failed":"MADE UP"}` + "\n", "the replay helper could not start"},
	} {
		t.Run(name, func(t *testing.T) {
			r.t = t
			r.e.host.SetChildArgs(saysArg, tc.says)
			job, result := r.replay(`{"range":"all"}`)
			if why, _ := job["error"].(string); why != tc.want || (job["state"] == "done") != (tc.want == "") || tc.want == "" && result == nil {
				t.Errorf("job %v, result %v, want the error %q", job, result, tc.want)
			}
			if w := r.do("GET", "/api/replay", ""); strings.Contains(w.Body.String(), "MADE UP") {
				t.Errorf("what the helper said is shown: %s", w.Body)
			}
		})
	}
	for _, count := range []string{"read", "skipped", "intakeTotal", "filteredTotal", "finished", "wouldSendTotal"} {
		for _, n := range []int{-1, 7} {
			t.Run(fmt.Sprintf("%s %d of 6", count, n), func(t *testing.T) {
				r.t = t
				r.e.host.SetChildArgs(saysArg, totals(fmt.Sprintf(`"%s":%d`, count, n)))
				if job, _ := r.replay(`{"range":"all"}`); job["error"] != none {
					t.Errorf("job %v, want the error %q", job, none)
				}
			})
		}
	}
}

// The answers of a helper that is far ahead of the other are not kept for ever: the
// two are fed together, so the other is stuck.
func TestReplayChildrenTooFarApart(t *testing.T) {
	const lines = 50_002
	recorded := make([]string, lines)
	for i := range recorded {
		recorded[i] = replayLine(i+1, "ABCD")
	}
	r := newReplayEnv(t, replayConfig, recorded)
	r.draftOps(`[{"op":"set","path":["ACARSProcessorSettings","LogLevel"],"value":"info"}]`)
	exits := make(chan (<-chan struct{}), 2)
	started := 0
	r.e.host.OnChildStart(func(cmd *exec.Cmd) {
		if started++; started == 1 {
			cmd.Args = []string{cmd.Args[0], seenArg, strconv.Itoa(lines)}
		} else {
			cmd.Args = []string{cmd.Args[0], hangArg}
		}
	}, func(_ *exec.Cmd, exited <-chan struct{}) { exits <- exited })
	job, result := r.replay(`{"range":"all"}`)
	if job["state"] != "failed" || job["error"] != "the replay helpers fell too far apart" || result != nil {
		t.Errorf("job %v, result %v", job, result)
	}
	for range 2 {
		<-<-exits
	}
}
