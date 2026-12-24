import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { stepsView } from "../assets/js/model.js";
import {
  CAPPED_WORDS, CHANGES, RECORDING_PATH, byStep, changeCounts, failedWords, initialChange, isRowId, jobState, opRev, progressDone, progressWords, recordingView,
  ranSeconds, recordingOffNote, recordingSetting, recordingWaitsForApply, rowsQuery, sentenceParts, signed, sourceOf, sourceSpan, staleness, startError, stepInfo, stepsConfig, turnOnError, turnOnOp,
} from "../assets/js/replaymodel.js";

const schema = JSON.parse(readFileSync(new URL("../../schema.json", import.meta.url), "utf8"));
const wordsOf = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8"));

// All made up, in the shapes the API sends.
const totals = (over) => ({
  read: 9, skipped: 0, intake: [], intakeTotal: 0, filtered: {}, notChecked: {}, annotatorSkipped: [], filteredTotal: 0, finished: 0,
  wouldSend: {}, wouldSendTotal: 0, seconds: 0.2, ...over,
});
const running = { rev: "R1", file: { Steps: [{ Filter: { Builtin: { MinTextLength: 15 } } }, { Annotate: { Tar1090: { URL: { $secret: "set" } } } }, { Filter: { Builtin: { BelowDistanceNm: 50 } } }, { Send: { Webhook: { URL: { $secret: "set" } } } }] }, steps: [{ id: "s1" }, { id: "s2" }, { id: "s3" }, { id: "s4" }] };
const result = (over) => ({
  source: { name: "Recording", lines: 9, from: "2025-12-22T13:00:00Z", to: "2025-12-22T13:06:16Z", capped: false },
  ranAt: "2026-12-22T14:00:00Z", runningRev: "R1", draftRev: "D1", stale: false,
  running: totals({ filtered: { s1: 2, s3: 1 }, notChecked: { s3: 1 }, annotatorSkipped: ["s2"], wouldSend: { Webhook: 6 }, wouldSendTotal: 6 }),
  draft: totals({ filtered: { s1: 1, s3: 2 }, notChecked: { s3: 1 }, annotatorSkipped: ["s2"], wouldSend: { Webhook: 6 }, wouldSendTotal: 6 }),
  newly: 1, nolonger: 1, same: 7, ...over,
});
const draftView = (over) => ({ rev: "D1", file: running.file, steps: running.steps.map((s) => ({ id: s.id, runningId: s.id, state: "same" })), deletedSteps: [], ...over });
const config = (draft) => ({ running, draft: draft === undefined ? draftView() : draft });

test("the totals go to the by-step table by step id, running beside draft, with the change", () => {
  const t = byStep(result(), config(), wordsOf, schema);
  assert.equal(t.hasDraft, true);
  assert.deepEqual(t.rows.map((r) => r.id), ["s1", "s2", "s3", "s4"]);
  const s1 = t.rows[0];
  assert.equal(s1.title, "Text length at least 15");
  assert.deepEqual(s1.checks, [], "a filter with one condition has no settings line: its title says it");
  assert.deepEqual([s1.running.n, s1.draft.n, s1.change], [2, 1, -1]);
  assert.equal(t.rows[2].change, 1);
  assert.equal(signed(-1), "\u22121");
  assert.equal(signed(2), "+2");
  assert.equal(signed(0), "0");
});

test("a step is named as the Pipeline page's list names it, and a check in the form's words", () => {
  const list = stepsView(config(), { schema, labels: wordsOf, counts: {} });
  const t = byStep(result(), config(), wordsOf, schema);
  assert.deepEqual(t.rows.map((r) => r.title), ["s1", "s2", "s3", "s4"].map((id) => list.byId[id].title));
  assert.deepEqual(t.rows.map((r) => r.title), ["Text length at least 15", "Position from tar1090", "Closer than 50 nm", "Webhook"]);
  // A boolean is its label, or the label and off; a number is the label and the value as the form writes it.
  const entry = { Filter: { Builtin: { HasText: true, Invert: false, MinTextLength: 100000 } } };
  assert.deepEqual(stepInfo(entry, wordsOf, schema).checks, ["Has text", "Invert each condition: off", "Text at least (characters): 100,000"], "two conditions keep both lines");
  assert.equal(stepInfo(entry, wordsOf, schema).checks.some((c) => /Min text length/.test(c)), false);
});

test("a moved step lines up by its id, and a new or deleted step has one side only", () => {
  const moved = draftView({
    steps: [{ id: "s3", runningId: "s3", state: "moved" }, { id: "s1", runningId: "s1", state: "moved" }, { id: "n1", runningId: null, state: "added" }, { id: "s4", runningId: "s4", state: "same" }],
    file: { Steps: [running.file.Steps[2], running.file.Steps[0], { Filter: { Builtin: { MaxTextLength: 300 } } }, running.file.Steps[3]] },
    deletedSteps: ["s2"],
  });
  const r = result({ draft: totals({ filtered: { s3: 3, s1: 2, n1: 1 }, wouldSend: { Webhook: 4 }, wouldSendTotal: 4 }) });
  const t = byStep(r, config(moved), wordsOf, schema);
  assert.deepEqual(t.rows.map((x) => x.id), ["s3", "s1", "n1", "s4", "s2"]);
  const [s3, s1, n1, , s2] = t.rows;
  assert.deepEqual([s3.running.n, s3.draft.n, s3.change], [1, 3, 2]);
  assert.equal(s3.pos, 1);
  assert.equal(s3.moved, 3, "it was step 3 in the running pipeline");
  assert.deepEqual([s1.running.n, s1.draft.n], [2, 2]);
  assert.equal(n1.running.kind, "absent");
  assert.equal(n1.draft.n, 1);
  assert.equal(n1.change, null);
  assert.equal(s2.draft.kind, "absent");
  assert.equal(s2.kind, "annotate");
});

test("a distance step with checks not made says so in its cell, and an annotator the recording lacked is Skipped", () => {
  const t = byStep(result(), config());
  const distance = t.rows[2];
  assert.equal(distance.running.n, 1);
  assert.equal(distance.running.notChecked, 1);
  assert.equal(distance.draft.notChecked, 1);
  assert.deepEqual(t.rows[1].running, { kind: "annotate", skipped: true });
  assert.deepEqual(t.rows[1].draft, { kind: "annotate", skipped: true });
  // Not skipped: the lookup ran from the recording.
  const none = byStep(result({ running: totals({ wouldSend: { Webhook: 6 } }), draft: totals() }), config());
  assert.deepEqual(none.rows[1].running, { kind: "annotate", skipped: false });
});

test("a send step counts the messages its receivers would send", () => {
  const t = byStep(result({ running: totals({ wouldSend: { Webhook: 5 } }), draft: totals({ wouldSend: { Webhook: 6 } }) }), config());
  const send = t.rows[3];
  assert.deepEqual([send.running.n, send.draft.n, send.change, send.running.unit], [5, 6, 1, "wouldsend"]);
});

test("a replay with no draft has one side, and no change", () => {
  const t = byStep(result({ draft: null, draftRev: "" }), config(null));
  assert.equal(t.hasDraft, false);
  assert.equal(t.rows.length, 4);
  assert.equal(t.rows[0].draft, null);
  assert.equal(t.rows[0].change, null);
  assert.equal(t.intake.draft, null);
});

test("numbers for a step the config no longer has are kept, in a row of their own", () => {
  const r = result({ running: totals({ filtered: { s1: 2, s9: 4 }, wouldSend: { Webhook: 1 } }) });
  const t = byStep(r, config(null));
  const extra = t.rows.find((x) => x.id === "s9");
  assert.equal(extra.running.n, 4);
  assert.equal(extra.title, "A step that has since changed");
});

test("the intake row compares the dropped messages", () => {
  const t = byStep(result({ running: totals({ intakeTotal: 3 }), draft: totals({ intakeTotal: 1 }) }), config());
  assert.deepEqual(t.intake, { running: 3, draft: 1 });
});

test("the sentence reads wouldSendTotal, which counts messages", () => {
  const text = (r) => sentenceParts(r).map((p) => p.text).join("");
  const r = result({ running: totals({ wouldSendTotal: 7, wouldSend: { Webhook: 7, Other: 7 } }), draft: totals({ wouldSendTotal: 1 }) });
  assert.equal(text(r), "Draft would send 1 message. Running would send 7 messages.");
  assert.deepEqual(sentenceParts(r).filter((p) => p.strong).map((p) => p.text), ["1", "7"]);
  assert.equal(text(result({ draft: null })), "Running would send 6 messages.");
});

test("the filters and their counts, and which one the page opens on", () => {
  assert.deepEqual(CHANGES, ["newly", "nolonger", "same", "all"]);
  const c = changeCounts(result());
  assert.deepEqual(c, { newly: 1, nolonger: 1, same: 7, all: 9 });
  assert.equal(initialChange(null, c), "newly");
  assert.equal(initialChange("same", c), "same");
  assert.equal(initialChange("<script>", c), "newly", "an address value that is not a filter is ignored");
  assert.equal(initialChange(null, { ...c, newly: 0 }), "nolonger");
  assert.equal(initialChange(null, { ...c, newly: 0, nolonger: 0 }), "all");
  assert.deepEqual(rowsQuery("nolonger", 50), { change: "nolonger", offset: 50, limit: 50 });
  assert.equal(rowsQuery("junk", 0).change, "all");
  assert.equal(isRowId("r12"), true);
  assert.equal(isRowId("m12"), false);
  assert.equal(isRowId("r12\"]"), false);
});

test("out of date: the draft, the running config, both, a draft begun or removed since", () => {
  const same = staleness(result(), config());
  assert.deepEqual(same, { stale: false, running: false, draft: false, words: "" });
  const edited = staleness(result(), config(draftView({ rev: "D2" })));
  assert.deepEqual([edited.stale, edited.draft, edited.running], [true, true, false]);
  assert.equal(edited.words, "The draft changed after this replay.");
  const applied = staleness(result(), { running: { ...running, rev: "R2" }, draft: draftView() });
  assert.equal(applied.words, "The running config changed after this replay.");
  const both = staleness(result(), { running: { ...running, rev: "R2" }, draft: draftView({ rev: "D2" }) });
  assert.equal(both.words, "The running config and the draft changed after this replay.");
  assert.equal(staleness(result(), config(null)).words, "The draft was removed or applied after this replay.");
  assert.equal(staleness(result({ draft: null, draftRev: "" }), config()).words, "A draft was started after this replay.");
  // The program's own word counts when the revs agree.
  assert.equal(staleness(result({ stale: true }), config()).stale, true);
  assert.equal(staleness(null, config()).stale, false);
});

test("the last job and its result: never, running, done, stopped with the previous result, failed", () => {
  assert.equal(jobState(null).state, "never");
  assert.equal(jobState({ job: null, result: result() }).state, "done");
  const job = (state, startedAt, over) => ({ id: "p2", state, done: { running: 0, draft: 0 }, total: 9, startedAt, error: null, ...over });
  assert.deepEqual(jobState({ job: job("done", "2026-12-22T13:59:00Z"), result: result() }), { state: "done", job: job("done", "2026-12-22T13:59:00Z"), previous: false });
  const stopped = jobState({ job: job("stopped", "2026-12-22T15:00:00Z"), result: result() });
  assert.equal(stopped.state, "stopped");
  assert.equal(stopped.previous, true, "the result is older than the stopped run");
  assert.equal(jobState({ job: job("running", "2026-12-22T15:00:00Z"), result: result() }).previous, true);
  assert.equal(jobState({ job: job("failed", "2026-12-22T15:00:00Z", { error: "the replay took too long and was stopped" }), result: null }).previous, false);
});

test("progress counts the slower side, in words", () => {
  const job = (running, draft, total = 9000) => ({ done: { running, draft }, total });
  assert.equal(progressDone(job(3200, 2800)), 2800);
  assert.equal(progressDone(job(3200, 0)), 3200);
  assert.equal(progressWords(job(3200, 3200), (n) => n.toLocaleString("en-US")), "Replaying 3,200 of 9,000 lines");
  assert.equal(progressWords({ done: { running: 0, draft: 0 }, total: 0 }), "Starting the replay");
});

test("a failed replay is the program's reason as a sentence", () => {
  assert.equal(failedWords({ error: "the replay took too long and was stopped" }), "The replay took too long and was stopped.");
  assert.equal(failedWords({ error: null }), "The replay did not finish.");
});

test("the recording: off, on with nothing kept, on and paused, on with lines", () => {
  assert.equal(recordingView(null).traffic, "off");
  assert.equal(recordingView({ recording: { enabled: false, lines: 0 } }).traffic, "off");
  assert.equal(recordingView({ recording: { enabled: true, paused: null, lines: 0 } }).traffic, "empty");
  const paused = recordingView({ recording: { enabled: true, paused: "low disk", lines: 0 } });
  assert.equal(paused.paused, "low disk");
  const ok = recordingView({ recording: { enabled: true, paused: null, lines: 9, bytes: 4000, from: "a", to: "b" } });
  assert.deepEqual([ok.traffic, ok.lines, ok.from], ["ok", 9, "a"]);
});

test("Turn on recording is one draft operation on the Recording setting, sent on the right revision", () => {
  const op = turnOnOp();
  assert.deepEqual(op.path, RECORDING_PATH);
  assert.deepEqual(RECORDING_PATH, ["ACARSProcessorSettings", "Recording", "KeepMegabytes"]);
  assert.equal(op.op, "set");
  assert.ok(op.value > 0 && op.value <= 2000);
  assert.equal(opRev({ running, draft: null }), "R1");
  assert.equal(opRev({ running, draft: { rev: "D1" } }), "D1");
});

test("the draft turning recording on waits for Apply, until the running config has it", () => {
  const on = { rev: "D3", effective: { ACARSProcessorSettings: { Recording: { KeepMegabytes: 100 } } } };
  const off = { rev: "R1", effective: { ACARSProcessorSettings: { Recording: { KeepMegabytes: 0 } } } };
  assert.equal(recordingSetting(on), 100);
  assert.equal(recordingSetting({ file: { ACARSProcessorSettings: { Recording: { KeepMegabytes: 7 } } }, effective: null }), 7);
  assert.equal(recordingSetting(null), 0);
  assert.equal(recordingWaitsForApply({ running: off, draft: on }), true);
  assert.equal(recordingWaitsForApply({ running: on, draft: on }), false);
  assert.equal(recordingWaitsForApply({ running: off, draft: null }), false);
});

test("a refused Turn on recording or Run replay is told in plain words", () => {
  assert.match(turnOnError({ code: "readonly", reason: "the config folder cannot be written" }), /cannot be changed here \(the config folder cannot be written\)/);
  assert.match(turnOnError({ code: "busy" }), /busy with another job/);
  assert.match(turnOnError({ code: "rev" }), /another tab/);
  assert.match(turnOnError({ unreachable: true }), /did not answer/);
  assert.match(startError({ code: "busy" }), /busy with another job/);
  assert.match(startError({ code: "no_recording" }), /no recording/);
  assert.equal(startError({ code: "x", message: "A sentence." }), "A sentence.");
});

test("a step's title is the Pipeline page's, and a filter says what it checks in the form's words; without the schema the kind's title", () => {
  assert.equal(stepInfo(running.file.Steps[1], wordsOf, schema).title, "Position from tar1090");
  assert.equal(stepInfo(running.file.Steps[3], wordsOf, schema).title, "Webhook");
  assert.deepEqual(stepInfo(running.file.Steps[2], wordsOf, schema).checks, [], "one condition: the title \"Closer than 50 nm\" already says it");
  assert.deepEqual(stepInfo({ Filter: { Builtin: { Invert: true, MinTextLength: 20 } } }, wordsOf, schema).checks, [], "an inverted one-condition filter is said by its title too");
  assert.deepEqual(stepInfo({ Filter: { Builtin: { InvertResult: true, MinTextLength: 20, MaxTextLength: 0 } } }, wordsOf, schema).checks, [], "so is an inverted result, and 0 is no condition");
  const onFail = stepInfo({ Filter: { Builtin: { Invert: true, MinTextLength: 20, FilterOnFailure: true } } }, wordsOf, schema).checks;
  assert.equal(onFail.length, 1, "a one-condition filter keeps the settings its title does not say");
  assert.notDeepEqual(onFail, stepInfo({ Filter: { Builtin: { MinTextLength: 20 } } }, wordsOf, schema).checks);
  assert.deepEqual(stepInfo(running.file.Steps[3], wordsOf, schema).checks, [], "only a filter lists what it checks");
  assert.equal(stepInfo(running.file.Steps[1], wordsOf).title, "Annotate tar1090");
  assert.deepEqual(stepInfo(running.file.Steps[0], wordsOf).checks, [], "without the schema nothing is guessed from an option's name");
});

test("no config read yet is not a change: a current result is not out of date", () => {
  assert.equal(staleness(result(), null).stale, false);
  assert.equal(staleness(result(), undefined).words, "");
});

test("the recording has three states: off with nothing kept, off with lines kept, and on", () => {
  const nothing = recordingView({ recording: { enabled: false, lines: 0 } });
  assert.deepEqual([nothing.traffic, nothing.enabled], ["off", false]);
  assert.equal(recordingOffNote(nothing, false), "", "Turn on recording is the page's action there, with no note");
  const kept = recordingView({ recording: { enabled: false, paused: null, lines: 9, bytes: 4000, from: "a", to: "b" } });
  assert.deepEqual([kept.traffic, kept.enabled, kept.lines], ["ok", false, 9]);
  assert.equal(recordingOffNote(kept, false, (n) => String(n)), "Recording is off, so no new lines are recorded. 9 lines are kept from before, and Run replay reads them.");
  assert.match(recordingOffNote(kept, true), /Recording is turned on in the draft and takes effect when the draft is applied\.$/);
  assert.match(recordingOffNote(recordingView({ recording: { enabled: false, lines: 1 } })), /1 line is kept/);
  const on = recordingView({ recording: { enabled: true, lines: 9 } });
  assert.deepEqual([on.traffic, on.enabled], ["ok", true]);
  assert.equal(recordingOffNote(on, false), "", "recording on has no off note");
  assert.equal(recordingView({ recording: { enabled: true, lines: 0 } }).enabled, true);
});

test("the source line is the result's own source, and says when the replay was capped", () => {
  const rec = { lines: 20, from: "x", to: "y" };
  assert.deepEqual(sourceOf(rec, null), { lines: 20, from: "x", to: "y", capped: false });
  assert.deepEqual(sourceOf(rec, result()), { lines: 9, from: "2025-12-22T13:00:00Z", to: "2025-12-22T13:06:16Z", capped: false });
  const capped = sourceOf(rec, result({ source: { name: "Recording", lines: 100000, from: null, to: null, capped: true } }));
  assert.equal(capped.capped, true);
  assert.equal(CAPPED_WORDS, "Capped: only the newest 100,000 lines were replayed");
});

test("the time a replay took is left out when the program sent none", () => {
  assert.equal(ranSeconds(0.2), " in 0.2 s");
  assert.equal(ranSeconds(0), " in 0.1 s");
  assert.equal(ranSeconds(undefined), "");
  assert.equal(ranSeconds(null), "");
  assert.equal(ranSeconds("garbage"), "");
});

test("steps the config no longer has are listed in step order: s2 before s10", () => {
  const r = result({ running: totals({ filtered: { s10: 1, s2: 1, s9: 1 } }), draft: null });
  const t = byStep(r, { running: { ...running, steps: [], file: { Steps: [] } }, draft: null });
  assert.deepEqual(t.rows.map((x) => x.id), ["s2", "s9", "s10"]);
});

test("a config with no running side is read as no change, not as an error", () => {
  for (const c of [{}, { running: null }, { running: {} }, { running: null, draft: null }, { draft: {} }]) {
    assert.doesNotThrow(() => staleness(result({ draftRev: "" }), c));
    assert.equal(staleness(result({ draftRev: "" }), c).running, false);
  }
  assert.equal(opRev({}), "");
  assert.equal(opRev({ running: null }), "");
});

test("the seconds a run took are said only when the program sent a number", () => {
  assert.equal(ranSeconds(2.34), " in 2.3 s");
  assert.equal(ranSeconds("2.5"), " in 2.5 s");
  for (const bad of ["", "  ", "x", null, undefined, NaN, {}, []]) assert.equal(ranSeconds(bad), "", String(bad));
});

test("the span of the source is one time when both are the same moment, and both otherwise", () => {
  assert.deepEqual(sourceSpan({ from: "2025-12-22T13:00:00Z", to: "2025-12-22T13:00:00Z" }), { at: "2025-12-22T13:00:00Z" });
  assert.deepEqual(sourceSpan({ from: "2025-12-22T13:00:00Z", to: "2025-12-22T13:00:00.000Z" }), { at: "2025-12-22T13:00:00Z" });
  assert.deepEqual(sourceSpan({ from: "2025-12-22T13:00:00Z", to: "2025-12-22T13:06:16Z" }), { from: "2025-12-22T13:00:00Z", to: "2025-12-22T13:06:16Z" });
  assert.equal(sourceSpan({ from: null, to: "2025-12-22T13:00:00Z" }), null);
  assert.equal(sourceSpan({ from: "no", to: "2025-12-22T13:00:00Z" }), null);
  assert.equal(sourceSpan(null), null);
});

test("a result is read with the config it was made for, never with another running one: an Apply numbers the steps anew", () => {
  const first = { Filter: { Builtin: { Emergency: true } } };
  const ran = config(draftView({ file: { Steps: [first, ...running.file.Steps] }, steps: [{ id: "n1", runningId: null }, ...running.steps.map((s) => ({ id: s.id, runningId: s.id }))] }));
  const r = result();
  // Applied: the draft's steps run now, and the new first step has the id the text filter had.
  const now = { running: { rev: "R2", file: ran.draft.file, steps: ["s1", "s2", "s3", "s4", "s5"].map((id) => ({ id })) }, draft: null };
  assert.equal(stepsConfig(r, ran, null), ran, "nothing changed yet");
  assert.equal(stepsConfig(r, now, ran), ran, "the page still has it");
  assert.equal(byStep(r, stepsConfig(r, now, ran), wordsOf, schema).rows.find((x) => x.running.n === 2).title, "Text length at least 15");
  assert.equal(stepsConfig(r, now, null), null, "a page that was opened later never had it");
  assert.equal(stepsConfig(r, now, now), null);
  // Only the draft changed: the running steps are the same in it, and one that was added can have the id of another step.
  const edited = config(draftView({ rev: "D2" }));
  assert.deepEqual(stepsConfig(r, edited, null), { ...edited, draft: null });
  assert.equal(stepsConfig(r, edited, ran), ran);
  assert.equal(stepsConfig(result({ draft: null, draftRev: "" }), now, null), null);
});
