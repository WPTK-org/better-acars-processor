package app_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// replayConfig has two filters on the length of the text and one receiver, which
// a replay never calls.
const replayConfig = `# A made-up config.
ACARSProcessorSettings:
  LogLevel: warn

Steps:
  - Filter:
      Builtin:
        MinTextLength: 3
  - Filter:
      Builtin:
        MaxTextLength: 9
  - Send:
      Webhook:
        URL: http://127.0.0.1:9/hook
        PayloadGoTemplate: x
`

// replayTexts are the texts of the made-up lines, by length: 2, 4, 5, 8, 10, 12.
var replayTexts = []string{"AB", "ABCD", "ABCDE", "ABCDEFGH", "ABCDEFGHIJ", "ABCDEFGHIJKL"}

// replayLine is an ACARS line of the made-up kind, for the n-th tail code.
func replayLine(n int, text string) string {
	return fmt.Sprintf(`{"timestamp":%d,"label":"H1","tail":"N%05d","text":%q}`, 1600000000+n, n, text)
}

func replayLines() []string {
	lines := make([]string, len(replayTexts))
	for i, text := range replayTexts {
		lines[i] = replayLine(i+1, text)
	}
	return lines
}

// writeRecording writes a segment of the recording as the recorder does, whose
// first line is numbered start, with the annotations of some of its lines.
func writeRecording(t *testing.T, dir string, start int, lines []string, ann map[int]string) {
	t.Helper()
	folder := filepath.Join(dir, "recording")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("%012d.jsonl", start)
	if err := os.WriteFile(filepath.Join(folder, "raw-"+name), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var sidecar strings.Builder
	for seq, by := range ann {
		fmt.Fprintf(&sidecar, `{"seq":%d,"by":%s}`+"\n", seq, by)
	}
	if err := os.WriteFile(filepath.Join(folder, "ann-"+name), []byte(sidecar.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// replayEnv is a Host over a recording of its own.
type replayEnv struct{ *draftEnv }

func newReplayEnv(t *testing.T, running string, lines []string) *replayEnv {
	t.Helper()
	d := newDraftEnv(t, running)
	t.Cleanup(d.e.host.Close)
	// No preview unless a test wants one.
	d.e.host.SetPreviewTimes(time.Hour, time.Hour)
	if lines != nil {
		writeRecording(t, d.e.dir, 1, lines, nil)
	}
	return &replayEnv{d}
}

func decode(t *testing.T, w interface{ Bytes() []byte }) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(w.Bytes(), &v); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, w.Bytes())
	}
	return v
}

// replay starts a replay of the whole recording and waits for the job to end.
func (r *replayEnv) replay(body string) (job, result map[string]any) {
	r.t.Helper()
	w := r.do("POST", "/api/replay", body)
	if w.Code != http.StatusAccepted {
		r.t.Fatalf("POST /api/replay: %d %s", w.Code, w.Body)
	}
	return r.wait()
}

// wait waits for the job that runs to end, and returns it and the result.
func (r *replayEnv) wait() (job, result map[string]any) {
	r.t.Helper()
	var answer map[string]any
	waitFor(r.t, "the replay to end", func() bool {
		answer = decode(r.t, r.do("GET", "/api/replay", "").Body)
		j, _ := answer["job"].(map[string]any)
		return j != nil && j["state"] != "running"
	})
	job, _ = answer["job"].(map[string]any)
	result, _ = answer["result"].(map[string]any)
	return job, result
}

func (r *replayEnv) rows(query string) (total int, rows []map[string]any) {
	r.t.Helper()
	w := r.do("GET", "/api/replay/rows"+query, "")
	if w.Code != http.StatusOK {
		r.t.Fatalf("GET /api/replay/rows%s: %d %s", query, w.Code, w.Body)
	}
	body := decode(r.t, w.Body)
	for _, row := range body["rows"].([]any) {
		rows = append(rows, row.(map[string]any))
	}
	return int(body["total"].(float64)), rows
}

func (r *replayEnv) draftOps(ops string) {
	r.t.Helper()
	if w := r.ops(ops); w.Code != http.StatusOK {
		r.t.Fatalf("draft ops: %d %s", w.Code, w.Body)
	}
}

func number(v any) int { n, _ := v.(float64); return int(n) }

func totalsOf(t *testing.T, result map[string]any, side string) map[string]any {
	t.Helper()
	totals, _ := result[side].(map[string]any)
	if totals == nil {
		t.Fatalf("no %s totals in %v", side, result)
	}
	return totals
}

// A draft that tightens the text length gives the right counts, and the rows
// that changed carry both traces. Rows are paged.
func TestReplayRowsPaged(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	// 8 or more: the 4 and 5 character texts no longer pass.
	r.draftOps(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":8}]`)
	job, result := r.replay(`{"range":"all"}`)
	if job["state"] != "done" || result == nil {
		t.Fatalf("job %v result %v", job, result)
	}
	if number(job["total"]) != 6 || number(result["nolonger"]) != 2 || number(result["newly"]) != 0 || number(result["same"]) != 4 {
		t.Errorf("total %v, newly %v, nolonger %v, same %v", job["total"], result["newly"], result["nolonger"], result["same"])
	}
	running, draft := totalsOf(t, result, "running"), totalsOf(t, result, "draft")
	if number(running["read"]) != 6 || number(running["filteredTotal"]) != 3 || number(running["wouldSendTotal"]) != 3 {
		t.Errorf("running totals: %v", running)
	}
	if number(draft["filteredTotal"]) != 5 || number(draft["wouldSendTotal"]) != 1 {
		t.Errorf("draft totals: %v", draft)
	}
	source := result["source"].(map[string]any)
	if source["name"] != "Recording" || number(source["lines"]) != 6 || source["capped"] != false || source["from"] == nil {
		t.Errorf("source: %v", source)
	}

	total, rows := r.rows("?change=nolonger")
	if total != 2 || len(rows) != 2 {
		t.Fatalf("nolonger: %d rows of %d", len(rows), total)
	}
	for _, row := range rows {
		draft := row["draft"].(map[string]any)
		if row["change"] != "nolonger" || draft["outcome"].(map[string]any)["state"] != "filtered" ||
			row["outcome"].(map[string]any)["state"] != "wouldsend" || len(row["trace"].([]any)) == 0 || len(draft["trace"].([]any)) == 0 {
			t.Errorf("row: %v", row)
		}
	}
	// Pages: newest first, and the offset and limit are kept to.
	total, all := r.rows("?change=all&limit=4")
	if total != 6 || len(all) != 4 {
		t.Fatalf("all: %d rows of %d", len(all), total)
	}
	_, rest := r.rows("?change=all&limit=4&offset=4")
	if len(rest) != 2 || number(rest[0]["seq"]) >= number(all[3]["seq"]) {
		t.Errorf("second page: %v", rest)
	}
	for _, bad := range []string{"?change=sideways", "?limit=x", "?offset=-1"} {
		if w := r.do("GET", "/api/replay/rows"+bad, ""); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	if total, rows := r.rows("?limit=1000"); total != 6 || len(rows) != 6 {
		t.Errorf("limit above the most: %d of %d", len(rows), total)
	}
}

// Without a draft there is one child and no draft side.
func TestReplayWithoutDraft(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	_, result := r.replay(`{"range":{"last":3}}`)
	if result["draft"] != nil || result["draftRev"] != "" || number(result["newly"])+number(result["nolonger"]) != 0 {
		t.Errorf("result: %v", result)
	}
	if got := number(totalsOf(t, result, "running")["read"]); got != 3 {
		t.Errorf("read %d, want the newest 3", got)
	}
	if source := result["source"].(map[string]any); source["capped"] != false {
		t.Errorf("a range of the last lines is not capped: %v", source)
	}
}

// A range by time keeps the lines whose messages are in it.
func TestReplayRangeByTime(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	from := time.Unix(1600000002, 0).UTC().Format(time.RFC3339)
	to := time.Unix(1600000004, 0).UTC().Format(time.RFC3339)
	job, result := r.replay(fmt.Sprintf(`{"range":{"from":%q,"to":%q}}`, from, to))
	if number(job["total"]) != 3 || number(totalsOf(t, result, "running")["read"]) != 3 {
		t.Errorf("job %v", job)
	}
	for _, bad := range []string{`{"range":"some"}`, `{"range":{"last":0}}`, `{"range":{"last":1,"from":"2020-01-01T00:00:00Z"}}`, `{"range":{"from":"2020-01-02T00:00:00Z","to":"2020-01-01T00:00:00Z"}}`, `{}`} {
		if w := r.do("POST", "/api/replay", bad); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
}

// No recording is a 404.
func TestReplayNoRecording(t *testing.T) {
	r := newReplayEnv(t, replayConfig, nil)
	w := r.do("POST", "/api/replay", `{"range":"all"}`)
	if w.Code != http.StatusNotFound || errorCode(t, w) != "no_recording" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if w := r.do("DELETE", "/api/replay", ""); w.Code != http.StatusNotFound || errorCode(t, w) != "not_running" {
		t.Errorf("DELETE: %d %s", w.Code, w.Body)
	}
	if got := decode(t, r.do("GET", "/api/replay", "").Body); got["job"] != nil || got["result"] != nil {
		t.Errorf("GET: %v", got)
	}
}

// The recorded annotations are used where the options of the module are the
// same, and the filter that needs them can check.
const distanceConfig = `# A made-up config.
ACARSProcessorSettings:
  LogLevel: warn

Steps:
  - Annotate:
      Tar1090:
        URL: http://127.0.0.1:9/tar1090
  - Filter:
      Builtin:
        BelowDistanceNm: 10
  - Send:
      Webhook:
        URL: http://127.0.0.1:9/hook
        PayloadGoTemplate: x
`

// tarHash is the hash the recording holds for the Tar1090 annotator of config.
func tarHash(t *testing.T, text string) string {
	t.Helper()
	loaded, _, err := config.Parse([]byte(text), t.TempDir(), config.Options{Sandbox: true})
	if err != nil {
		t.Fatal(err)
	}
	return app.OptionsHash(&loaded.Config.Steps[0].Annotate.Tar1090)
}

func tarAnnotation(hash string, nm float64) string {
	return fmt.Sprintf(`{"Tar1090Annotator":{"hash":%q,"fields":{"ACARSProcessor.AircraftDistanceNm":%v,"Tar1090Annotator.AircraftDistanceNm":%v}}}`, hash, nm, nm)
}

func TestReplayUsesRecordedAnnotations(t *testing.T) {
	r := newReplayEnv(t, distanceConfig, nil)
	hash := tarHash(t, distanceConfig)
	lines := []string{replayLine(1, "ABCDEFGHIJ"), replayLine(2, "ABCDEFGHIJ"), replayLine(3, "ABCDEFGHIJ")}
	writeRecording(t, r.e.dir, 1, lines, map[int]string{
		1: tarAnnotation(hash, 25),   // far: filtered
		2: tarAnnotation(hash, 3),    // near: passes
		3: tarAnnotation("other", 3), // made with other options: not used
	})
	_, result := r.replay(`{"range":"all"}`)
	running := totalsOf(t, result, "running")
	if number(running["filteredTotal"]) != 1 || number(running["wouldSendTotal"]) != 2 {
		t.Errorf("totals: %v", running)
	}
	if got := running["filtered"].(map[string]any); number(got["s2"]) != 1 {
		t.Errorf("filtered by step: %v", got)
	}
	// Line 3's annotation does not match, so its distance was not checked.
	if got := running["notChecked"].(map[string]any); number(got["s2"]) != 1 || len(got) != 1 {
		t.Errorf("not checked: %v", got)
	}
	if got := running["annotatorSkipped"].([]any); len(got) != 1 || got[0] != "s1" {
		t.Errorf("annotator skipped: %v", got)
	}
	_, rows := r.rows("?change=all")
	byText := map[int]map[string]any{}
	for _, row := range rows {
		byText[number(row["seq"])] = row
	}
	if row := byText[1]; row["outcome"].(map[string]any)["state"] != "filtered" {
		t.Errorf("line 1: %v", row)
	} else if trace := row["trace"].([]any)[0].(map[string]any); trace["result"] != "added" || trace["ms"] != nil {
		t.Errorf("the recorded annotation's row: %v", trace)
	}
	row := byText[3]
	outcome := row["outcome"].(map[string]any)
	if unchecked, _ := outcome["unchecked"].([]any); len(unchecked) != 1 || unchecked[0] != "s2" || outcome["state"] != "wouldsend" {
		t.Errorf("line 3 outcome: %v", outcome)
	}
	if trace := row["trace"].([]any)[0].(map[string]any); trace["result"] != "skipped" {
		t.Errorf("line 3 annotate row: %v", trace)
	}
}

// A distance filter on a recording without annotations is not checked, and the
// totals and the rows say so.
func TestReplayNotCheckedTotals(t *testing.T) {
	r := newReplayEnv(t, distanceConfig, []string{replayLine(1, "ABCDEFGHIJ"), replayLine(2, "ABCDEFGHIJ")})
	_, result := r.replay(`{"range":"all"}`)
	running := totalsOf(t, result, "running")
	if got := running["notChecked"].(map[string]any); number(got["s2"]) != 2 {
		t.Errorf("not checked: %v", got)
	}
	if got := running["annotatorSkipped"].([]any); len(got) != 1 || got[0] != "s1" {
		t.Errorf("annotator skipped: %v", got)
	}
	if number(running["filteredTotal"]) != 0 || number(running["wouldSendTotal"]) != 2 {
		t.Errorf("a check that was not made filtered or sent wrongly: %v", running)
	}
	_, rows := r.rows("")
	for _, row := range rows {
		unchecked, _ := row["outcome"].(map[string]any)["unchecked"].([]any)
		if len(unchecked) != 1 || unchecked[0] != "s2" {
			t.Errorf("row outcome: %v", row["outcome"])
		}
	}
}

const modelNumberConfig = `
ACARSProcessorSettings:
  LogLevel: warn

Steps:
  - Annotate:
      LLM:
        URL: http://127.0.0.1:9
        Model: made-up
        UserPrompt: Rate it.
        MessageTextLeavesThisMachine: true
  - Filter:
      Builtin:
        LLMProcessedNumberAbove: 50
  - Filter:
      Builtin:
        LLMProcessedNumberBelow: 90
  - Send:
      Webhook:
        URL: http://127.0.0.1:9/hook
        PayloadGoTemplate: x
`

// The number a model gave a message is whole when it is added and a JSON number
// in the recording: a replay checks it as the live run did.
func TestReplayChecksAModelsNumber(t *testing.T) {
	r := newReplayEnv(t, modelNumberConfig, nil)
	loaded := parse(t, modelNumberConfig)
	hash := app.OptionsHash(&loaded.Steps[0].Annotate.LLM)
	lines, ann := []string{}, map[int]string{}
	for i, n := range []int64{10, 60, 95} {
		lines = append(lines, replayLine(i+1, "ABCDEFGHIJ"))
		by, err := json.Marshal(app.Annotations{"LLMAnnotator": {Hash: hash, Fields: map[string]any{"ACARSProcessor.LLMProcessedNumber": n}}})
		if err != nil {
			t.Fatal(err)
		}
		ann[i+1] = string(by)
	}
	writeRecording(t, r.e.dir, 1, lines, ann)
	_, result := r.replay(`{"range":"all"}`)
	running := totalsOf(t, result, "running")
	if got := running["filtered"].(map[string]any); number(got["s2"]) != 1 || number(got["s3"]) != 1 {
		t.Errorf("filtered by step: %v", got)
	}
	if got := running["notChecked"].(map[string]any); len(got) != 0 || number(running["wouldSendTotal"]) != 1 {
		t.Errorf("totals: %v", running)
	}
}

// After a step is moved in the draft, the draft's totals are keyed by the id the
// step had, not by its place.
func TestReplayStepIDsAfterMove(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	r.draftOps(`[{"op":"moveStep","from":1,"to":0}]`)
	_, result := r.replay(`{"range":"all"}`)
	running, draft := totalsOf(t, result, "running"), totalsOf(t, result, "draft")
	want := map[string]int{"s1": 1, "s2": 2}
	for name, totals := range map[string]map[string]any{"running": running, "draft": draft} {
		got := totals["filtered"].(map[string]any)
		if len(got) != 2 || number(got["s1"]) != want["s1"] || number(got["s2"]) != want["s2"] {
			t.Errorf("%s filtered by step: %v, want %v", name, got, want)
		}
	}
	// Moving filters changes nothing about which lines are sent.
	if number(result["newly"])+number(result["nolonger"]) != 0 {
		t.Errorf("changed: %v", result)
	}
}

// A result is stale once the draft or the running config is not the one it was
// made with.
func TestReplayResultStale(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	_, result := r.replay(`{"range":"all"}`)
	if result["stale"] != false {
		t.Fatalf("a new result is stale: %v", result)
	}
	r.draftOps(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":8}]`)
	got := decode(t, r.do("GET", "/api/replay", "").Body)
	if got["result"].(map[string]any)["stale"] != true {
		t.Errorf("the result after a draft write is not stale")
	}
	_, result = r.replay(`{"range":"all"}`)
	if result["stale"] != false || result["draftRev"] == "" {
		t.Errorf("a result of the draft: %v", result)
	}
	if w := r.do("DELETE", "/api/draft", "", withHeader("If-Match", r.rev())); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE /api/draft: %d", w.Code)
	}
	got = decode(t, r.do("GET", "/api/replay", "").Body)
	if got["result"].(map[string]any)["stale"] != true {
		t.Errorf("the result after the draft was removed is not stale")
	}
	// The running config changing (Apply, Restore) makes it stale too.
	_, result = r.replay(`{"range":"all"}`)
	if result["stale"] != false {
		t.Fatalf("a new result is stale: %v", result)
	}
	r.e.host.SetRunning([]byte(replayConfig + "# applied\n"))
	if got := decode(t, r.do("GET", "/api/replay", "").Body); got["result"].(map[string]any)["stale"] != true {
		t.Errorf("the result after the running config changed is not stale")
	}
}

// What a replay is busy with: a second replay, apply, restore and reload answer
// 409 busy while it runs. Editing the draft does not: the result goes stale.
func TestReplayBusyRoutes(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	r.draftOps(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":8}]`)
	if _, result := r.replay(`{"range":"all"}`); result["stale"] != false {
		t.Fatalf("a new result is stale: %v", result)
	}
	r.e.host.SetChildArgs("-replay-child-hang")
	if w := r.do("POST", "/api/replay", `{"range":"all"}`); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/api/replay", `{"range":"all"}`},
		{"POST", "/api/apply", `{"rev":"x"}`},
		{"POST", "/api/restore", `{}`},
		{"POST", "/api/reload", `{}`},
	} {
		if w := r.do(tc.method, tc.path, tc.body); w.Code != http.StatusConflict || errorCode(t, w) != "busy" {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
	// The draft can be edited, and the result of the replay before is then stale.
	r.draftOps(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":9}]`)
	if got := decode(t, r.do("GET", "/api/replay", "").Body); got["result"].(map[string]any)["stale"] != true {
		t.Errorf("the result after an edit during a replay is not stale: %v", got["result"])
	}
	// And removed.
	if w := r.do("DELETE", "/api/draft", "", withHeader("If-Match", r.rev())); w.Code != http.StatusNoContent {
		t.Errorf("DELETE /api/draft during a replay: %d %s", w.Code, w.Body)
	}
	// Reading stays open, and so does Stop.
	if w := r.do("GET", "/api/config", ""); w.Code != http.StatusOK {
		t.Errorf("GET /api/config: %d", w.Code)
	}
	if w := r.do("DELETE", "/api/replay", ""); w.Code != http.StatusNoContent {
		t.Errorf("DELETE: %d %s", w.Code, w.Body)
	}
	job, _ := r.wait()
	if job["state"] != "stopped" {
		t.Errorf("job: %v", job)
	}
}

// A replay does not start while Apply, Restore or Reload runs.
func TestReplayRefusedWhileAnotherJobRuns(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	release := r.e.host.HoldJob()
	if w := r.do("POST", "/api/replay", `{"range":"all"}`); w.Code != http.StatusConflict || errorCode(t, w) != "busy" {
		t.Errorf("a replay during another job: %d %s", w.Code, w.Body)
	}
	// Draft writes are refused too, as they were.
	if w := r.ops(`[]`); w.Code != http.StatusConflict {
		t.Errorf("a draft write during another job: %d", w.Code)
	}
	release()
	if job, _ := r.replay(`{"range":"all"}`); job["state"] != "done" {
		t.Errorf("job: %v", job)
	}
}

// A replay posted once the Host is closing is refused, and not waited for.
func TestReplayRefusedWhileClosing(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	r.e.host.Close()
	if w := r.do("POST", "/api/replay", `{"range":"all"}`); w.Code != http.StatusConflict {
		t.Errorf("a replay after Close: %d %s", w.Code, w.Body)
	}
}

// Stop ends both children within a second, and the result before is kept.
func TestReplayStop(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	r.draftOps(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":8}]`)
	_, before := r.replay(`{"range":"all"}`)
	if before == nil {
		t.Fatal("no first result")
	}
	var mu sync.Mutex
	var exits []<-chan struct{}
	r.e.host.OnChildStart(nil, func(_ *exec.Cmd, exited <-chan struct{}) {
		mu.Lock()
		exits = append(exits, exited)
		mu.Unlock()
	})
	r.e.host.SetChildArgs("-replay-child-hang")
	if w := r.do("POST", "/api/replay", `{"range":"all"}`); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	waitFor(t, "both children to start", func() bool { mu.Lock(); defer mu.Unlock(); return len(exits) == 2 })
	began := time.Now()
	if w := r.do("DELETE", "/api/replay", ""); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE: %d %s", w.Code, w.Body)
	}
	for _, exited := range exits {
		select {
		case <-exited:
		case <-time.After(time.Second):
			t.Fatal("a child was still there a second after Stop")
		}
	}
	if took := time.Since(began); took > time.Second {
		t.Errorf("Stop took %s", took)
	}
	job, after := r.wait()
	if job["state"] != "stopped" || job["error"] != nil {
		t.Errorf("job: %v", job)
	}
	if after == nil || after["ranAt"] != before["ranAt"] {
		t.Errorf("the previous result was not kept: %v", after)
	}
}

// A child that never answers is killed at the limit, and the job fails.
func TestReplayChildTimeout(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	r.e.host.SetChildArgs("-replay-child-hang")
	r.e.host.SetReplayLimits(300*time.Millisecond, time.Minute)
	started := make(chan (<-chan struct{}), 1)
	r.e.host.OnChildStart(nil, func(_ *exec.Cmd, c <-chan struct{}) { started <- c })
	job, result := r.replay(`{"range":"all"}`)
	if job["state"] != "failed" || job["error"] == nil || result != nil {
		t.Errorf("job %v result %v", job, result)
	}
	select {
	case <-<-started:
	case <-time.After(time.Second):
		t.Error("the child outlived the limit")
	}
}

// A draft that fails the check fails the job with a sentence of the program's.
func TestReplayBadDraft(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	r.draftOps(`[{"op":"set","path":["ACARSProcessorSettings","Timezone"],"value":"Nowhere/Land"}]`)
	job, _ := r.replay(`{"range":"all"}`)
	if job["state"] != "failed" || job["error"] != "the draft config does not pass the check" {
		t.Errorf("job: %v", job)
	}
}

// A helper that says something it should not is killed, and nothing of it is
// shown.
func TestReplayChildNonsense(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	r.e.host.SetChildArgs("-replay-child-nonsense")
	job, _ := r.replay(`{"range":"all"}`)
	if job["state"] != "failed" || job["error"] != "the replay helper ended without an answer" {
		t.Errorf("job: %v", job)
	}
}

// The status shows the job, and Close ends one that runs.
func TestReplayStatusAndClose(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	if r.e.host.Status().Replay != nil || r.e.host.Status().Preview != nil {
		t.Error("a status with no job shows one")
	}
	started := make(chan (<-chan struct{}), 1)
	r.e.host.OnChildStart(nil, func(_ *exec.Cmd, c <-chan struct{}) { started <- c })
	r.e.host.SetChildArgs("-replay-child-hang")
	r.do("POST", "/api/replay", `{"range":"all"}`)
	var exited <-chan struct{}
	select {
	case exited = <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the child did not start")
	}
	waitFor(t, "the job", func() bool { return r.e.host.Status().Replay != nil })
	job, _ := json.Marshal(r.e.host.Status().Replay)
	if !strings.Contains(string(job), `"state":"running"`) {
		t.Errorf("status replay: %s", job)
	}
	r.e.host.Close()
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Error("Close left the child running")
	}
}

// previewSetup is a Host with a running config, lines in its ring and the
// records of those lines, as the live run would have made them.
func previewSetup(t *testing.T, running string, texts ...string) (*replayEnv, []int64) {
	t.Helper()
	r := newReplayEnv(t, running, nil)
	var seqs []int64
	steps := parse(t, running).Steps
	p := app.NewPipeline(steps, core.NewStore())
	p.NoSend = true
	p.Records = r.e.host.Records()
	for i, text := range texts {
		line := replayLine(i+1, text)
		seq := r.e.host.AddRingLine(line, nil)
		msg, err := app.DecodeLine([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		item := core.NewItem(msg)
		item.Trace.Seq = seq
		p.Process(item)
		seqs = append(seqs, seq)
	}
	return r, seqs
}

func parse(t *testing.T, text string) config.Config {
	t.Helper()
	loaded, _, err := config.Parse([]byte(text), t.TempDir(), config.Options{Sandbox: true})
	if err != nil {
		t.Fatal(err)
	}
	return loaded.Config
}

// The preview attaches the draft's outcome, trace and change to the records of
// the lines it ran over, and not to others.
func TestPreviewAttachesDraftAndUnchecked(t *testing.T) {
	r, seqs := previewSetup(t, replayConfig, "ABCD", "ABCDEFGH", "AB")
	r.e.host.SetPreviewTimes(20*time.Millisecond, time.Millisecond)
	if got := r.e.host.Messages().Preview; got != nil {
		t.Errorf("a preview with no draft: %v", got)
	}
	before := r.e.host.Records().List()
	if len(before) != 3 || before[0].Draft != nil || before[0].Change != "" {
		t.Fatalf("records before: %v", before)
	}
	r.draftOps(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":8}]`)
	var status map[string]any
	waitFor(t, "the preview", func() bool {
		data, _ := json.Marshal(r.e.host.Status().Preview)
		status = nil
		_ = json.Unmarshal(data, &status)
		return status != nil && status["state"] == "done"
	})
	if status["draftRev"] != r.rev() || status["reason"] != nil {
		t.Errorf("status: %v", status)
	}
	bySeq := map[int64]app.Record{}
	for _, rec := range r.e.host.Messages().Messages {
		bySeq[rec.Seq] = rec
	}
	if len(bySeq) != 3 {
		t.Fatalf("records: %v", bySeq)
	}
	// seqs are in the order of the texts: ABCD, ABCDEFGH, AB.
	for i, want := range []string{"nolonger", "same", "same"} {
		rec := bySeq[seqs[i]]
		if rec.Draft == nil || rec.Change != want || rec.Seq == 0 {
			t.Errorf("record %d: change %q, draft %v", i, rec.Change, rec.Draft)
		}
	}
	if d := bySeq[seqs[0]].Draft; d.Outcome.State != "filtered" || len(d.Trace) == 0 {
		t.Errorf("ABCD draft: %v", d)
	}
	// The messages carry the preview's status under the names of the contract.
	var preview map[string]any
	data, _ := json.Marshal(r.e.host.Messages().Preview)
	if err := json.Unmarshal(data, &preview); err != nil || preview["state"] != "done" || preview["draftRev"] != r.rev() || preview["reason"] != nil || preview["ranAt"] == nil || len(preview) != 4 {
		t.Errorf("the messages hold the preview status %s", data)
	}
	// The draft going clears what the preview attached.
	if w := r.do("DELETE", "/api/draft", "", withHeader("If-Match", r.rev())); w.Code != http.StatusNoContent {
		t.Fatal(w.Code)
	}
	for _, rec := range r.e.host.Messages().Messages {
		if rec.Draft != nil || rec.Change != "" {
			t.Errorf("a record keeps the draft's side after the draft is gone: %v", rec)
		}
	}
	if r.e.host.Status().Preview != nil {
		t.Error("a preview without a draft")
	}
}

// With no annotations in the ring, a distance filter in the draft says its
// check was not made, and the unchecked step is on the draft's outcome.
func TestPreviewUnchecked(t *testing.T) {
	r, _ := previewSetup(t, replayConfig, "ABCDEFGH")
	r.e.host.SetPreviewTimes(20*time.Millisecond, time.Millisecond)
	r.draftOps(`[{"op":"insertStep","index":1,"step":{"Filter":{"Builtin":{"BelowDistanceNm":10}}}}]`)
	waitFor(t, "the preview", func() bool {
		recs := r.e.host.Messages().Messages
		return len(recs) == 1 && recs[0].Draft != nil
	})
	rec := r.e.host.Messages().Messages[0]
	if got := rec.Draft.Outcome.Unchecked; len(got) != 1 || got[0] != "n1" {
		t.Errorf("unchecked: %v", got)
	}
	if rec.Change != "same" {
		t.Errorf("change %q", rec.Change)
	}
}

// preview writes ops to the draft and waits for its preview to be made.
func (r *replayEnv) preview(ops string) {
	r.t.Helper()
	r.e.host.SetPreviewTimes(20*time.Millisecond, time.Millisecond)
	r.draftOps(ops)
	rev := r.rev()
	waitFor(r.t, "the preview", func() bool { return previewIs(r, rev, "done") })
}

// The age of a message is what it was when its line was received, in the preview as
// in the live run: these are years old.
func TestPreviewChecksTheAge(t *testing.T) {
	text := strings.Replace(replayConfig, "MinTextLength: 3", "MinTextLength: 3\n        MaxAgeSeconds: 300", 1)
	r, _ := previewSetup(t, text, "ABCDEFGH")
	r.preview(`[{"op":"set","path":["Steps",1,"Filter","Builtin","MaxTextLength"],"value":10}]`)
	rec := r.e.host.Messages().Messages[0]
	if rec.Outcome.Option != "MaxAgeSeconds" || rec.Draft == nil || rec.Draft.Outcome.Option != "MaxAgeSeconds" || rec.Change != "same" {
		t.Errorf("live %+v, draft %+v, change %q", rec.Outcome, rec.Draft, rec.Change)
	}
	r.preview(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MaxAgeSeconds"],"value":2000000000}]`)
	if rec = r.e.host.Messages().Messages[0]; rec.Draft == nil || rec.Draft.Outcome.State != "wouldsend" || len(rec.Draft.Outcome.Unchecked) != 0 || rec.Change != "newly" {
		t.Errorf("with a longer age: draft %+v, change %q", rec.Draft, rec.Change)
	}
}

// A message that the draft drops at intake makes no trace in the helper. It is shown
// as dropped before the steps, not as a message without a preview.
func TestPreviewOfAMessageDroppedAtIntake(t *testing.T) {
	r, _ := previewSetup(t, replayConfig, "ABCDEFGH")
	r.preview(`[{"op":"set","path":["ACARSProcessorSettings","ACARSHub","Intake","DropLabels"],"value":["H1"]}]`)
	rec := r.e.host.Messages().Messages[0]
	if rec.Draft == nil || rec.Change != "nolonger" || rec.Draft.Outcome.State != core.StateFiltered || rec.Draft.Outcome.Detail != "dropped before the steps" {
		t.Errorf("draft %+v, change %q", rec.Draft, rec.Change)
	}
}

// The time of a preview is when it took the messages, not when it was done: one that
// came meanwhile is not in it.
func TestPreviewSaysWhenItTookTheMessages(t *testing.T) {
	r, _ := previewSetup(t, replayConfig, "ABCDEFGH")
	started := make(chan time.Time, 1)
	r.e.host.OnChildStart(func(*exec.Cmd) { started <- time.Now() }, nil)
	r.preview(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":4}]`)
	var status app.PreviewStatus
	data, err := json.Marshal(r.e.host.Status().Preview)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &status); err != nil {
		t.Fatal(err)
	}
	if at := <-started; status.RanAt.IsZero() || status.RanAt.After(at) {
		t.Errorf("the preview is of %v, and its helper started at %v", status.RanAt, at)
	}
}

// A message that the public kill switch stopped got past every filter. The preview of
// a draft that changes nothing about it does not call it newly sent.
func TestPreviewWithThePublicKillSwitchOn(t *testing.T) {
	kill := filepath.Join(t.TempDir(), "kill")
	if err := os.WriteFile(kill, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(replayConfig, "LogLevel: warn", "LogLevel: warn\n  PhotoLookup: false\n  PublicKillSwitchFile: "+filepath.ToSlash(kill), 1)
	text = strings.Replace(text, "PayloadGoTemplate: x", "PayloadGoTemplate: x\n        Public: true\n        AllowUnredactedPublic: true", 1)
	r := newReplayEnv(t, text, nil)
	testutil.UseConfig(t, parse(t, text))
	p := app.NewPipeline(config.Active.Steps, core.NewStore())
	p.Records = r.e.host.Records()
	line := replayLine(1, "ABCDEFGH")
	msg, err := app.DecodeLine([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	item := core.NewItem(msg)
	item.Trace.Seq = r.e.host.AddRingLine(line, nil)
	p.Process(item)
	live := r.e.host.Messages().Messages[0]
	if result := live.Trace[len(live.Trace)-1].Result; result != core.ResultKilled {
		t.Fatalf("the kill switch did not stop the message: %q", result)
	}
	r.preview(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":4}]`)
	if rec := r.e.host.Messages().Messages[0]; rec.Draft == nil || rec.Draft.Outcome.State != "wouldsend" || rec.Change != "same" {
		t.Errorf("live %+v, draft %+v, change %q", rec.Outcome, rec.Draft, rec.Change)
	}
	r.preview(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":9}]`)
	if rec := r.e.host.Messages().Messages[0]; rec.Change != "nolonger" {
		t.Errorf("a draft that filters it: change %q", rec.Change)
	}
}

// The recording does not say when a line was received, so a replay cannot tell how
// old a message was then: it says that this was not checked, on both sides.
func TestReplayDoesNotCheckTheAge(t *testing.T) {
	text := strings.Replace(replayConfig, "MinTextLength: 3", "MinTextLength: 3\n        MaxAgeSeconds: 300", 1)
	r := newReplayEnv(t, text, replayLines())
	r.draftOps(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MaxAgeSeconds"],"value":5}]`)
	_, result := r.replay(`{"range":"all"}`)
	for _, side := range []string{"running", "draft"} {
		totals := totalsOf(t, result, side)
		// The line of two characters is stopped by the text length before that.
		if got := totals["notChecked"].(map[string]any); number(got["s1"]) != 5 {
			t.Errorf("%s: not checked %v", side, got)
		}
		if got := totals["filtered"].(map[string]any); number(got["s1"]) != 1 {
			t.Errorf("%s: filtered %v", side, got)
		}
	}
	_, rows := r.rows("")
	for _, row := range rows {
		outcome := row["outcome"].(map[string]any)
		if unchecked, _ := outcome["unchecked"].([]any); outcome["state"] == "wouldsend" && (len(unchecked) != 1 || unchecked[0] != "s1") {
			t.Errorf("a row that would be sent does not say that a check was not made: %v", outcome)
		}
	}
}

// An age that is not known does not make FilterOnFailure drop a message, and does not
// keep Unless from keeping one: a live run knows the age. Every such message says that
// a check was not made.
func TestReplayOfAnAgeThatDecides(t *testing.T) {
	for name, c := range map[string]struct {
		filter          string
		sent, unchecked int
	}{
		// Of the six lines five are long enough for this step, and three for the next.
		"FilterOnFailure": {"MinTextLength: 3\n        MaxAgeSeconds: 300\n        FilterOnFailure: true", 3, 5},
		// All six are too short, and are kept. Four are short enough for the next step.
		"Unless": {"MinTextLength: 1000\n      Unless:\n        MaxAgeSeconds: 300", 4, 6},
	} {
		// Each closes its Host before the next one starts.
		t.Run(name, func(t *testing.T) {
			r := newReplayEnv(t, strings.Replace(replayConfig, "MinTextLength: 3", c.filter, 1), replayLines())
			job, result := r.replay(`{"range":"all"}`)
			if job["state"] != "done" {
				t.Fatal(job)
			}
			running := totalsOf(t, result, "running")
			if number(running["wouldSendTotal"]) != c.sent || number(running["notChecked"].(map[string]any)["s1"]) != c.unchecked {
				t.Error(running)
			}
		})
	}
}

// previewIs tells whether the preview's status is for draftRev and in state.
func previewIs(r *replayEnv, draftRev, state string) bool {
	data, _ := json.Marshal(r.e.host.Status().Preview)
	var status map[string]any
	return json.Unmarshal(data, &status) == nil && status != nil && status["draftRev"] == draftRev && status["state"] == state
}

// Five quick writes to the draft start one run of the preview, not five, and it
// is of the last draft.
func TestPreviewDebounce(t *testing.T) {
	r, seqs := previewSetup(t, replayConfig, "ABCD", "ABCDEFGH")
	r.e.host.SetPreviewTimes(500*time.Millisecond, 10*time.Second)
	for _, value := range []int{4, 5, 6, 7, 8} {
		r.draftOps(fmt.Sprintf(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":%d}]`, value))
	}
	last := r.rev()
	waitFor(t, "the preview of the last write", func() bool { return previewIs(r, last, "done") })
	if n := r.e.host.PreviewChildren(); n != 1 {
		t.Errorf("%d helpers for five writes", n)
	}
	// ABCD only stops passing with the last write's 8.
	for _, rec := range r.e.host.Messages().Messages {
		if rec.Seq == seqs[0] && rec.Change != "nolonger" {
			t.Errorf("ABCD: %q", rec.Change)
		}
	}
}

// A replay gives the helpers to itself: the preview that waits is dropped, so is
// one that runs, and the preview is run again once the replay is over.
func TestPreviewGivesWayToReplay(t *testing.T) {
	r, _ := previewSetup(t, replayConfig, "ABCD")
	writeRecording(t, r.e.dir, 1, replayLines(), nil)
	// A preview that waits.
	r.e.host.SetPreviewTimes(time.Hour, time.Hour)
	r.draftOps(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":8}]`)
	if r.e.host.Status().Preview == nil {
		t.Fatal("no preview is waiting")
	}
	r.e.host.SetChildArgs("-replay-child-hang")
	started := make(chan struct{}, 2)
	r.e.host.OnChildStart(nil, func(*exec.Cmd, <-chan struct{}) {
		select {
		case started <- struct{}{}:
		default:
		}
	})
	if w := r.do("POST", "/api/replay", `{"range":"all"}`); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := r.e.host.Status().Preview; got != nil {
		t.Errorf("the preview was not cancelled by the replay: %v", got)
	}
	// Both helpers, the running config's and the draft's, are started with the
	// arguments they were told before those are changed.
	for range 2 {
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("the replay did not start its helpers")
		}
	}
	// Once it is over, the preview of the draft runs again.
	r.e.host.SetChildArgs(app.ChildArg)
	r.e.host.SetPreviewTimes(20*time.Millisecond, time.Millisecond)
	if w := r.do("DELETE", "/api/replay", ""); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE: %d %s", w.Code, w.Body)
	}
	r.wait()
	waitFor(t, "the preview after the replay", func() bool { return previewIs(r, r.rev(), "done") })
	for _, rec := range r.e.host.Messages().Messages {
		if rec.Draft == nil {
			t.Errorf("a record without the draft's side after the preview: %v", rec)
		}
	}
}

// A replay posted while the preview's helper runs ends it, and does not wait for
// it.
func TestReplayEndsAPreviewThatRuns(t *testing.T) {
	r, _ := previewSetup(t, replayConfig, "ABCD")
	writeRecording(t, r.e.dir, 1, replayLines(), nil)
	var mu sync.Mutex
	var exits []<-chan struct{}
	r.e.host.OnChildStart(nil, func(_ *exec.Cmd, c <-chan struct{}) { mu.Lock(); exits = append(exits, c); mu.Unlock() })
	r.e.host.SetChildArgs("-replay-child-hang")
	r.e.host.SetPreviewTimes(20*time.Millisecond, time.Millisecond)
	r.draftOps(`[{"op":"set","path":["Steps",0,"Filter","Builtin","MinTextLength"],"value":8}]`)
	waitFor(t, "the preview's helper", func() bool { return r.e.host.PreviewChildren() == 1 })
	waitFor(t, "its start", func() bool { mu.Lock(); defer mu.Unlock(); return len(exits) == 1 })
	if w := r.do("POST", "/api/replay", `{"range":"all"}`); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	mu.Lock()
	preview := exits[0]
	mu.Unlock()
	select {
	case <-preview:
	case <-time.After(5 * time.Second):
		t.Error("the preview's helper was left running by the replay")
	}
	if got := r.e.host.Status().Preview; got != nil {
		t.Errorf("the preview of a replayed draft shows: %v", got)
	}
	r.do("DELETE", "/api/replay", "")
	r.wait()
}

// A write after Close, such as the one a replay makes as it ends, starts no
// preview: its timer would be one that Close never stops and waits on.
func TestReplayCloseThenDraftWrite(t *testing.T) {
	r := newReplayEnv(t, replayConfig, replayLines())
	r.e.host.Close()
	r.draftOps(`[{"op":"set","path":["ACARSProcessorSettings","Timezone"],"value":"UTC"}]`)
	if r.e.host.Status().Preview != nil {
		t.Error("a preview was scheduled after Close")
	}
}

// A message whose decoder gives a far-off time, such as milliseconds where
// seconds belong, is shown and replayed as one without a time.
func TestMessageWithAFarOffTime(t *testing.T) {
	const far = `{"timestamp":1600000000000,"label":"H1","tail":"N00001","text":"ABCDEFGH"}`
	r := newReplayEnv(t, replayConfig, append(replayLines(), far))
	testutil.UseConfig(t, parse(t, replayConfig))
	msg, err := app.DecodeLine([]byte(far))
	if err != nil {
		t.Fatal(err)
	}
	p := app.NewPipeline(config.Active.Steps, core.NewStore())
	p.NoSend = true
	p.Records = r.e.host.Records()
	p.Process(core.NewItem(msg))
	for _, path := range []string{"/api/messages", "/api/status"} {
		if w := r.do("GET", path, ""); w.Code != http.StatusOK || !json.Valid(w.Body.Bytes()) {
			t.Errorf("%s: status %d, %q", path, w.Code, w.Body)
		}
	}
	if job, _ := r.replay(`{"range":"all"}`); job["state"] != "done" {
		t.Errorf("the replay: %v", job)
	}
}
