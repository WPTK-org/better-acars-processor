import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { BAR_STATES, barState, changeRows, checkVerdict, heldProblems, newerJob, pathInfo, revertOp, stageLine, typedWords, valueWords } from "../assets/js/draftmodel.js";
import { stepsView } from "../assets/js/model.js";
import { NO_RESTART_MS, conditions } from "../assets/js/store.js";

const schema = JSON.parse(readFileSync(new URL("../../schema.json", import.meta.url), "utf8"));
const labels = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8"));

// ---------- Made-up data in the shapes the API sends ----------

const T0 = Date.parse("2026-12-23T12:00:00Z");
const iso = (ms) => new Date(ms).toISOString();

const filterStep = { Filter: { Builtin: { MinTextLength: 20 } } };
const hookStep = { Send: { Webhook: { URL: "http://127.0.0.1:9/hook" } } };
const running = {
  rev: "r1", file: { Steps: [filterStep, hookStep] }, effective: { Steps: [filterStep, hookStep] },
  yaml: { steps: ["Filter:\n  Builtin:\n    MinTextLength: 20\n", "Send:\n  Webhook:\n    URL: http://127.0.0.1:9/hook\n"] },
  steps: [{ id: "s1" }, { id: "s2" }],
};
const check = (lines = ["config.yaml can be used"], ok = true) => ({ ok, exit: ok ? 0 : 78, lines });

/** A draft over `running`: the steps after the edit, with the changes the program would list. */
function draftOf(over = {}) {
  const steps = over.fileSteps || [{ Filter: { Builtin: { MinTextLength: 40 } } }, hookStep];
  return {
    rev: "d1", savedAt: iso(T0 - 60000), file: { Steps: steps }, effective: { Steps: steps },
    yaml: { steps: steps.map(() => "") },
    steps: over.steps || [{ id: "s1", runningId: "s1", state: "changed" }, { id: "s2", runningId: "s2", state: "same" }],
    deletedSteps: [], check: check(),
    changes: [{ path: ["Steps", 0, "Filter", "Builtin", "MinTextLength"], stepId: "s1", from: 20, to: 40, kind: "set" }],
    ...over,
  };
}
const configOf = (draft) => ({ running, draft: draft === undefined ? draftOf() : draft, defaults: { settings: {}, modules: {} } });

const statusOf = (over = {}) => ({
  run: { id: 1, state: "running", startedAt: iso(T0 - 3600000), mode: "normal", lines: [] },
  files: { config: "/data/config.yaml", draft: "/data/config.draft.yaml", previous: "/data/config.previous.yaml", configExists: true, draftExists: true, previousExists: true, changedOnDisk: false },
  readOnly: null, warnings: [], sources: [], counts: { waitingDelayed: 0 }, apply: null, replay: null, ...over,
});
const storeState = (status, extra = {}) => ({ session: "in", answering: true, slow: false, status, now: () => T0, ...extra });
const job = (over = {}) => ({
  id: "j1", kind: "apply", stage: 1, stages: ["Checking draft", "Keeping previous", "Replacing config", "Restarting"], stageStartedAt: iso(T0 - 5000),
  state: "running", lines: [], changes: 1, startedAt: iso(T0 - 5000), endedAt: null, runningSince: null, ...over,
});
const stateOf = (o) => barState({ state: storeState(statusOf(o.status), o.store), config: "config" in o ? o.config : configOf(), problems: o.problems, refusal: o.refusal, job: o.job }).state;

// ---------- The states of the bar ----------

test("no draft is nodraft, and a draft with changes is draft", () => {
  assert.equal(stateOf({ config: configOf(null) }), "nodraft");
  assert.equal(stateOf({}), "draft");
  assert.equal(barState({ state: storeState(statusOf()), config: configOf() }).changes, 1);
});

test("a draft with no change in its list is commentsonly: only comments or layout differ", () => {
  assert.equal(stateOf({ config: configOf(draftOf({ changes: [] })) }), "commentsonly");
});

test("a typed value the page holds is a problem, and Apply is off for it", () => {
  const problems = [{ stepId: "s1", label: "Minimum length", text: "Enter a number." }];
  const m = barState({ state: storeState(statusOf()), config: configOf(), problems });
  assert.equal(m.state, "problem");
  assert.equal(m.off.apply, "problems");
  assert.equal(m.off.review, "");
});

test("a draft whose check fails is checkfailed with the program's lines, and Apply is off", () => {
  const bad = draftOf({ check: check(["error: Steps[0]: made-up problem"], false) });
  const m = barState({ state: storeState(statusOf()), config: configOf(bad) });
  assert.equal(m.state, "checkfailed");
  assert.deepEqual(m.lines, ["error: Steps[0]: made-up problem"]);
  assert.equal(m.off.apply, "check");
});

test("an Apply the check refused is checkfailed with the job's lines, and Apply stays on", () => {
  const refused = job({ state: "checkfailed", stage: 1, lines: ["error: made-up line"], endedAt: iso(T0 - 1000) });
  const m = barState({ state: storeState(statusOf({ apply: refused })), config: configOf() });
  assert.equal(m.state, "checkfailed");
  assert.deepEqual(m.lines, ["error: made-up line"]);
  assert.equal(m.off.apply, "");
});

test("a result older than the draft is not shown again", () => {
  const refused = job({ state: "checkfailed", lines: ["error: old"], endedAt: iso(T0 - 600000) });
  assert.equal(barState({ state: storeState(statusOf({ apply: refused })), config: configOf() }).state, "draft");
});

test("a draft that does not decode is draftunparsed, with the check lines", () => {
  const broken = draftOf({ effective: null, check: check(["error: could not parse"], false) });
  const m = barState({ state: storeState(statusOf()), config: configOf(broken) });
  assert.equal(m.state, "draftunparsed");
  assert.deepEqual(m.lines, ["error: could not parse"]);
  assert.equal(m.off.apply, "unparsed");
});

test("a draft file the program will not use is unusable, found from the status warning", () => {
  // The sentence is the program's own, from its code.
  const code = readFileSync(new URL("../../internal/app/configfiles.go", import.meta.url), "utf8");
  const [, end] = /draftWarning\(\) string \{[^}]*return reason \+ "([^"]+)"/.exec(code);
  const warning = "the draft file is larger than 1 MiB" + end;
  const m = barState({ state: storeState(statusOf({ warnings: [warning] })), config: configOf(null) });
  assert.equal(m.state, "unusable");
  assert.equal(m.off.discard, "");
  assert.equal(barState({ state: storeState(statusOf({ warnings: ["something else"] })), config: configOf(null) }).state, "nodraft");
});

test("waiting, filechanged, revconflict and busy come from what the program answered", () => {
  assert.equal(barState({ state: storeState(statusOf()), config: configOf(), refusal: { kind: "apply", code: "waiting", count: 3 } }).count, 3);
  assert.equal(stateOf({ refusal: { kind: "apply", code: "waiting", count: 3 } }), "waiting");
  const m = barState({ state: storeState(statusOf()), config: configOf(), refusal: { kind: "apply", code: "file_changed", diff: ["- A: 1", "+ A: 2"] } });
  assert.equal(m.state, "filechanged");
  assert.deepEqual(m.diff, ["- A: 1", "+ A: 2"]);
  assert.equal(stateOf({ refusal: { kind: "apply", code: "rev" } }), "revconflict");
  assert.equal(stateOf({ refusal: { kind: "apply", code: "busy" } }), "busy");
});

test("a config.yaml changed on disk is filechanged, with or without a draft", () => {
  const files = { ...statusOf().files, changedOnDisk: true };
  assert.equal(stateOf({ status: { files } }), "filechanged");
  assert.equal(stateOf({ status: { files }, config: configOf(null) }), "filechanged");
});

test("a job that runs is applying, with its stage and the seconds in Restarting", () => {
  const at4 = job({ stage: 4, stageStartedAt: iso(T0 - 12000) });
  const m = barState({ state: storeState(statusOf({ apply: at4 })), config: configOf() });
  assert.equal(m.state, "applying");
  assert.equal(m.stage, 4);
  assert.equal(m.seconds, 12);
  assert.equal(stageLine(m, (key, v) => key + JSON.stringify(v)), 'stageSeconds{"name":"Restarting","n":4,"seconds":"12 seconds"}');
  const at2 = barState({ state: storeState(statusOf({ apply: job({ stage: 2 }) })), config: configOf() });
  assert.equal(stageLine(at2, (key, v) => key + JSON.stringify(v)), 'stage{"name":"Keeping previous","n":2}');
  assert.equal(at2.off.apply, "job");
  assert.equal(at2.off.review, "job");
});

test("norestart: the Restarting stage failed, the run failed, or 30 s without an answer after stage 4 began", () => {
  const failed = job({ stage: 4, state: "failed", lines: ["error: could not start"], endedAt: iso(T0) });
  assert.equal(stateOf({ status: { apply: failed } }), "norestart");
  assert.deepEqual(barState({ state: storeState(statusOf({ apply: failed })), config: configOf() }).lines, ["error: could not start"]);
  assert.equal(stateOf({ status: { run: { id: 2, state: "failed", startedAt: null, mode: "normal", lines: ["error: x"] } }, config: configOf(null) }), "norestart");
  // Offline during stage 4: applying until 30 s have gone by, then norestart.
  const at4 = statusOf({ apply: job({ stage: 4, stageStartedAt: iso(T0) }) });
  const offlineAt = (ms) => barState({ state: { ...storeState(at4), answering: false, now: () => T0 + ms }, config: configOf() });
  assert.equal(offlineAt(NO_RESTART_MS - 1).state, "applying");
  assert.equal(offlineAt(NO_RESTART_MS + 1).state, "norestart");
  // Offline in an earlier stage is only offline.
  const at2 = statusOf({ apply: job({ stage: 2, stageStartedAt: iso(T0) }) });
  assert.equal(barState({ state: { ...storeState(at2), answering: false, now: () => T0 + 60000 }, config: configOf() }).state, "applying");
});

test("a run that failed before an Apply began is applying until stage 4, not norestart", () => {
  const status = statusOf({ apply: job({ stage: 2 }), run: { id: 2, state: "failed", startedAt: null, mode: "normal", lines: [] } });
  assert.equal(barState({ state: storeState(status), config: configOf() }).state, "applying");
});

test("a finished job with no newer draft is applied; a newer draft takes the bar back", () => {
  const done = job({ state: "done", stage: 4, endedAt: iso(T0 - 2000), runningSince: iso(T0 - 2000) });
  const m = barState({ state: storeState(statusOf({ apply: done })), config: configOf(null) });
  assert.equal(m.state, "applied");
  assert.equal(m.canRestore, true);
  assert.equal(m.at, iso(T0 - 2000));
  assert.equal(barState({ state: storeState(statusOf({ apply: done })), config: configOf(draftOf({ savedAt: iso(T0 - 1000) })) }).state, "draft");
  // The draft the job applied can still be in the page for a moment.
  assert.equal(barState({ state: storeState(statusOf({ apply: done })), config: configOf(draftOf({ savedAt: iso(T0 - 9000) })) }).state, "applied");
});

test("a job that failed in stage 2 or 3 is applyfailed, with the files as they were", () => {
  const failed = job({ stage: 3, state: "failed", lines: ["the config could not be replaced"], endedAt: iso(T0 - 1000) });
  const m = barState({ state: storeState(statusOf({ apply: failed })), config: configOf() });
  assert.equal(m.state, "applyfailed");
  assert.deepEqual(m.lines, ["the config could not be replaced"]);
});

test("a read-only config is readonly with its reason; Reload is still allowed", () => {
  const m = barState({ state: storeState(statusOf({ readOnly: { reason: "the config folder cannot be written" } })), config: configOf(null) });
  assert.equal(m.state, "readonly");
  assert.equal(m.reason, "the config folder cannot be written");
  assert.equal(m.off.apply, "readonly");
  assert.equal(m.off.restore, "readonly");
  assert.equal(m.off.discard, "readonly");
  assert.equal(m.off.reload, "");
});

test("a program that does not answer turns every write off, with the reason", () => {
  const m = barState({ state: { ...storeState(statusOf()), answering: false }, config: configOf() });
  assert.equal(m.state, "draft");
  for (const key of ["apply", "restore", "reload", "discard", "revert"]) assert.equal(m.off[key], "offline", key);
  assert.equal(m.off.review, "");
});

test("a running replay turns Apply, Restore and Reload off and says where to stop it", () => {
  const m = barState({ state: storeState(statusOf({ replay: { id: "p1", state: "running" } })), config: configOf() });
  assert.equal(m.replayRunning, true);
  for (const key of ["apply", "restore", "reload"]) assert.equal(m.off[key], "replay", key);
  // Draft edits stay allowed while a replay runs: it works on copies of both configs.
  assert.equal(m.off.revert, "");
  assert.equal(m.off.discard, "");
});

test("every state the bar can show has a condition that reaches it", () => {
  const seen = new Set();
  const warning = "the draft cannot be read, so it is not used and no change is made to it: discard it to start again";
  const cases = [
    {}, { config: configOf(null) }, { config: configOf(draftOf({ changes: [] })) },
    { problems: [{ stepId: "s1", label: "x", text: "y" }] },
    { config: configOf(draftOf({ check: check(["error: x"], false) })) },
    { config: configOf(draftOf({ effective: null, check: check(["error: x"], false) })) },
    { config: configOf(null), status: { warnings: [warning] } },
    { refusal: { kind: "apply", code: "waiting", count: 1 } }, { refusal: { kind: "apply", code: "file_changed", diff: [] } },
    { refusal: { kind: "apply", code: "rev" } }, { refusal: { kind: "apply", code: "busy" } },
    { status: { apply: job() } },
    { status: { apply: job({ state: "done", stage: 4, endedAt: iso(T0 - 1000) }) }, config: configOf(null) },
    { status: { apply: job({ state: "failed", stage: 3, endedAt: iso(T0 - 1000) }) } },
    { status: { apply: job({ state: "failed", stage: 4, endedAt: iso(T0 - 1000) }) } },
    { status: { readOnly: { reason: "r" } } },
  ];
  for (const c of cases) seen.add(stateOf(c));
  assert.deepEqual([...BAR_STATES].filter((s) => !seen.has(s)), []);
  assert.deepEqual([...seen].filter((s) => !BAR_STATES.includes(s)), []);
});

test("the newest copy of a job wins: by its start, by id, then ended, then stage", () => {
  assert.equal(newerJob(job({ id: "j9" }), job({ id: "j1", startedAt: iso(T0) })).id, "j1", "the program was started again");
  assert.equal(newerJob(job({ id: "j1" }), job({ id: "j2" })).id, "j2");
  assert.equal(newerJob(job({ id: "j2" }), job({ id: "j1" })).id, "j2");
  assert.equal(newerJob(job({ stage: 2 }), job({ stage: 3 })).stage, 3);
  assert.equal(newerJob(job({ stage: 4 }), job({ stage: 2 })).stage, 4);
  assert.equal(newerJob(job({ state: "done", stage: 4 }), job({ state: "running", stage: 4 })).state, "done");
  assert.equal(newerJob(null, job()).id, "j1");
  assert.equal(newerJob(job(), null).id, "j1");
});

// ---------- Review changes ----------

test("paths get their label from the schema's definitions, as the forms do", () => {
  const a = pathInfo(schema, labels, ["Steps", 0, "Filter", "Builtin", "MinTextLength"]);
  assert.equal(a.label, labels.labels["BuiltinFilter.MinTextLength"]);
  assert.equal(a.context, "");
  const b = pathInfo(schema, labels, ["Steps", 1, "Send", "Webhook", "URL"]);
  assert.equal(b.label, labels.labels[b.lk]);
  assert.ok(b.label && b.label !== "URL");
  const list = pathInfo(schema, labels, ["Steps", 0, "Filter", "Geofence", "Zones", 2]);
  assert.equal(list.list, true);
  assert.match(list.context, /, item 3$/);
  assert.equal(list.noun, labels.nouns["GeofenceFilter.Zones"]);
  // An entry of a map is named by its own text; a path the schema does not know falls back to words made from the name.
  assert.equal(pathInfo(schema, labels, ["Nothing"]).mapKey, "Nothing");
  // Where a secret goes, also for one in a list or a part of the object that has the address.
  const hook = ["Steps", 1, "Send", "Webhook"];
  assert.deepEqual(pathInfo(schema, labels, [...hook, "Headers", 0, "Value"]).sentTo, [[...hook, "URL"]]);
  assert.deepEqual(pathInfo(schema, labels, [...hook, "Method"]).sentTo, []);
});

test("a changed setting is one row with its label and the running and draft values", () => {
  const groups = changeRows(configOf(), { schema, labels });
  assert.equal(groups.length, 1);
  assert.equal(groups[0].heading, "Step 1 · " + stepsView(configOf(), { schema, labels, counts: {} }).steps[0].title);
  const [row] = groups[0].rows;
  assert.equal(row.label, labels.labels["BuiltinFilter.MinTextLength"]);
  assert.equal(row.running, "20");
  assert.equal(row.draft, "40");
  assert.deepEqual(row.revert, { op: "revert", path: ["Steps", 0, "Filter", "Builtin", "MinTextLength"] });
  assert.doesNotMatch(row.label + row.running + row.draft, /MinTextLength/);
});

test("a value that was not set reads Not set, a boolean reads On or Off", () => {
  const draft = draftOf({
    changes: [
      { path: ["Steps", 0, "Filter", "Builtin", "MinTextLength"], stepId: "s1", from: null, to: 40, kind: "set" },
      { path: ["Steps", 0, "Filter", "Builtin", "MinTextLength"], stepId: "s1", from: 40, to: null, kind: "unset" },
    ],
  });
  const rows = changeRows(configOf(draft), { schema, labels })[0].rows;
  assert.equal(rows[0].running, labels.draftbar.dialog.notSet);
  assert.equal(rows[1].draft, labels.draftbar.dialog.notSet);
  assert.equal(valueWords(true, { lk: "" }, labels), "On");
  assert.equal(valueWords(false, { lk: "" }, labels), "Off");
});

test("a list of secrets reads Set, Changed or its references, and no sentence has what was typed in it", () => {
  const path = ["Steps", 1, "Send", "Apprise", "URLs"];
  const kept = { $secret: "set" };
  const refs = ["${MADE_UP_ONE}", "${MADE_UP_TWO}"];
  const change = (from, to) => ({ path, stepId: "s2", from, to, kind: "set" });
  const rows = changeRows(configOf(draftOf({ changes: [change(null, [kept, kept]), change([kept], [kept, kept]), change(refs, [kept])] })), { schema, labels })[0].rows;
  const d = labels.draftbar.dialog;
  assert.deepEqual(rows.map((r) => [r.running, r.draft]), [[d.notSet, d.set], [d.set, d.changed], [refs.join(", "), d.set]]);
  const op = { op: "set", path, value: ["made-up://one"] };
  assert.equal(typedWords(op, pathInfo(schema, labels, path), labels), "");
  assert.deepEqual(pathInfo(schema, labels, path).sentTo, [["Steps", 1, "Send", "Apprise", "URL"]]);
});

test("an added step says None for what is running and reverts by its draft id", () => {
  const steps = [{ Filter: { Builtin: { MinTextLength: 20 } } }, hookStep, { Send: { Webhook: { URL: "http://127.0.0.1:9/new" } } }];
  const draft = draftOf({
    fileSteps: steps, steps: [{ id: "s1", runningId: "s1", state: "same" }, { id: "s2", runningId: "s2", state: "same" }, { id: "n1", runningId: null, state: "added" }],
    changes: [{ path: ["Steps", 2], stepId: "n1", from: null, to: steps[2], kind: "stepAdded" }],
  });
  const groups = changeRows(configOf(draft), { schema, labels });
  const row = groups[0].rows[0];
  assert.equal(row.label, labels.draftbar.dialog.stepAdded);
  assert.equal(row.running, labels.draftbar.dialog.none);
  assert.deepEqual(row.revert, { op: "revertStep", id: "n1" });
  assert.match(groups[0].heading, /^Step 3 · /);
});

test("a deleted step is a row of its own, Draft says None, and Revert sends revertStep with its running id", () => {
  const draft = draftOf({
    fileSteps: [{ Filter: { Builtin: { MinTextLength: 20 } } }], steps: [{ id: "s1", runningId: "s1", state: "same" }], deletedSteps: ["s2"],
    changes: [{ path: ["Steps", 1], stepId: "s2", from: hookStep, to: null, kind: "stepDeleted" }],
  });
  const [g] = changeRows(configOf(draft), { schema, labels });
  assert.match(g.heading, /^Deleted step · /);
  assert.equal(g.rows[0].label, labels.draftbar.dialog.stepDeleted);
  assert.equal(g.rows[0].draft, labels.draftbar.dialog.none);
  assert.notEqual(g.rows[0].running, labels.draftbar.dialog.none);
  assert.deepEqual(g.rows[0].revert, { op: "revertStep", id: "s2" });
});

test("a moved step reverts by its running id and reads its two places", () => {
  const draft = draftOf({
    fileSteps: [hookStep, filterStep], steps: [{ id: "s2", runningId: "s2", state: "moved" }, { id: "s1", runningId: "s1", state: "moved" }],
    changes: [{ path: ["Steps", 0], stepId: "s2", from: 1, to: 0, kind: "stepMoved" }],
  });
  const row = changeRows(configOf(draft), { schema, labels })[0].rows[0];
  assert.equal(row.running, "Step 2");
  assert.equal(row.draft, "Step 1");
  assert.deepEqual(row.revert, { op: "revertStep", id: "s2" });
});

test("a list item that was added reverts the list, and its running side is None", () => {
  const zone = { Name: "Made Up Area", Points: [] };
  const draft = draftOf({ changes: [{ path: ["Steps", 0, "Filter", "Geofence", "Zones", 0], stepId: "s1", from: null, to: zone, kind: "itemAdded" }] });
  const row = changeRows(configOf(draft), { schema, labels })[0].rows[0];
  assert.equal(row.running, labels.draftbar.dialog.none);
  assert.match(row.label, /added$/);
  assert.deepEqual(row.revert, { op: "revert", path: ["Steps", 0, "Filter", "Geofence", "Zones"] });
  assert.match(row.draft, /Made Up Area/);
});

test("a secret never shows its value: a changed one reads Changed, one that is set Set, a reference its text", () => {
  const secretPath = ["Steps", 1, "Send", "Webhook", "Headers", 0, "Value"];
  const d = labels.draftbar.dialog;
  const rowFor = (from, to) => changeRows(configOf(draftOf({ changes: [{ path: secretPath, stepId: "s2", from, to, kind: "set" }] })), { schema, labels })[0].rows[0];
  const changed = rowFor({ $secret: "set" }, { $secret: "set" });
  assert.equal(changed.running, d.set);
  assert.equal(changed.draft, d.changed);
  const added = rowFor(null, { $secret: "set" });
  assert.equal(added.running, d.notSet);
  assert.equal(added.draft, d.set);
  const ref = rowFor(null, "${MADE_UP_KEY}");
  assert.equal(ref.draft, "${MADE_UP_KEY}");
});

test("a change outside any step is grouped under Settings", () => {
  const draft = draftOf({ changes: [{ path: ["ACARSProcessorSettings", "LogLevel"], stepId: null, from: "warn", to: "debug", kind: "set" }] });
  const [g] = changeRows(configOf(draft), { schema, labels });
  assert.equal(g.heading, labels.draftbar.dialog.settings);
  // The words labels.json has for a setting's own values are used.
  const words = labels.values["ACARSProcessorSettings.LogLevel"];
  assert.equal(g.rows[0].running, words.warn);
  assert.equal(g.rows[0].draft, words.debug);
  assert.deepEqual(g.rows[0].revert, { op: "revert", path: ["ACARSProcessorSettings", "LogLevel"] });
});

test("the rows of a draft with no draft, or no change, are none", () => {
  assert.deepEqual(changeRows(configOf(null), { schema, labels }), []);
  assert.deepEqual(changeRows(configOf(draftOf({ changes: [] })), { schema, labels }), []);
});

test("revertOp picks revertStep for steps, the list for items, the path for a setting", () => {
  const view = stepsView(configOf(), { schema, labels, counts: {} });
  assert.deepEqual(revertOp({ kind: "set", path: ["A", "B"] }, view), { op: "revert", path: ["A", "B"] });
  assert.deepEqual(revertOp({ kind: "itemMoved", path: ["A", "L", 3] }, view), { op: "revert", path: ["A", "L"] });
  assert.deepEqual(revertOp({ kind: "stepAdded", stepId: "n2", path: ["Steps", 2] }, view), { op: "revertStep", id: "n2" });
});

test("the check's verdict heads its lines: failed, passed, or passed with warnings", () => {
  assert.equal(checkVerdict({ ok: false, lines: ["error: x"] }, labels).text, "Check failed");
  assert.equal(checkVerdict({ ok: true, lines: ["config.yaml can be used"] }, labels).text, "Check passed");
  const w = checkVerdict({ ok: true, lines: ["warning: made-up", "warning: another", "config.yaml can be used"] }, labels);
  assert.equal(w.text, "Check passed, 2 warnings");
  assert.equal(w.ok, true);
  assert.equal(checkVerdict({ ok: true, lines: ["warning: one"] }, labels).text, "Check passed, 1 warning");
});

// ---------- Problems the page holds ----------

test("held values become problems named by step position and label, never an option name", () => {
  const view = stepsView(configOf(), { schema, labels, counts: {} });
  const held = new Map([[JSON.stringify(["Steps", 1, "Send", "Webhook", "URL"]), "Enter an address."]]);
  const [p] = heldProblems(held, view, schema, labels);
  assert.equal(p.stepId, "s2");
  assert.equal(p.pos, 2);
  assert.equal(p.text, "Enter an address.");
  assert.doesNotMatch(p.label, /^URL$/);
  assert.deepEqual(heldProblems(new Map([["not json{", "x"]]), view, schema, labels), []);
  assert.deepEqual(heldProblems(new Map([[JSON.stringify(["Steps", 9, "Filter"]), "x"]]), view, schema, labels), []);
});

// ---------- The words are all in labels.json ----------

test("every key the bar and the dialog read exists in labels.json", () => {
  const d = labels.draftbar;
  for (const key of [
    "running", "count", "commentsOnly", "written", "review", "apply", "applying", "applyAgain", "applyAnyway", "restoreAnyway", "reloadAnyway", "restore", "loadFile", "discard", "keep",
    "close", "cancel", "dismiss", "barLabel", "configChanged", "tryAgain", "openReplay", "revert", "stage", "stageSeconds", "applied", "restored", "reloaded", "norestart", "notstarted", "checkfailed", "checkfailedLive",
    "applyfailed", "unparsed", "unusable", "waitingOne", "waitingMany", "filechanged", "diff", "revconflict", "busyReplay", "busyJob", "readonly", "readonlyShort", "noPrevious", "noDraft", "sameAsRunning",
  ]) assert.ok(typeof d[key] === "string" && d[key], key);
  for (const key of ["offline", "job", "replay", "readonly", "problems", "check", "unparsed"]) assert.ok(d.off[key], "off." + key);
  for (const key of ["notChecked", "arrow", "discardConflict", "discarded", "reverted"]) assert.ok(d.dialog[key], "dialog." + key);
});

// ---------- Rules that were found missing in review ----------

test("a job that failed in Restarting does not hide a newer draft; a run that is down still does", () => {
  const failed = job({ stage: 4, state: "failed", lines: ["error: could not start"], endedAt: iso(T0 - 5000) });
  const newer = configOf(draftOf({ savedAt: iso(T0 - 1000) }));
  assert.equal(barState({ state: storeState(statusOf({ apply: failed })), config: newer }).state, "draft");
  assert.equal(barState({ state: storeState(statusOf({ apply: failed })), config: configOf(draftOf({ savedAt: iso(T0 - 9000) })) }).state, "norestart");
  const down = { id: 2, state: "failed", startedAt: null, mode: "normal", lines: ["error: x"] };
  assert.equal(barState({ state: storeState(statusOf({ apply: failed, run: down })), config: newer }).state, "norestart");
});

test("a failed Restarting stage that a newer draft outdates, with the program not answering, is the draft state with Apply off", () => {
  const failed = job({ stage: 4, state: "failed", lines: ["error: could not start"], endedAt: iso(T0 - 5000) });
  const newer = configOf(draftOf({ savedAt: iso(T0 - 1000) }));
  const m = barState({ state: storeState(statusOf({ apply: failed }), { answering: false }), config: newer });
  assert.equal(m.state, "draft");
  assert.equal(m.off.apply, "offline");
  assert.equal(m.offline, true);
});

test("a job the page started counts as applying before any status arrived", () => {
  const m = barState({ state: storeState(null), config: configOf(), job: job({ stage: 1 }) });
  assert.equal(m.state, "applying");
  assert.equal(m.off.apply, "job");
});

test("a draft written at the very moment the job ended is the draft it applied", () => {
  const at = iso(T0 - 2000);
  const done = job({ state: "done", stage: 4, endedAt: at, runningSince: at });
  assert.equal(barState({ state: storeState(statusOf({ apply: done })), config: configOf(draftOf({ savedAt: at })) }).state, "applied");
});

test("the one rule for a program that did not come back is the store's: the bar reads conditions.restartLost", () => {
  const at4 = statusOf({ apply: job({ stage: 4, stageStartedAt: iso(T0 - 31000) }) });
  const offline = { ...storeState(at4), answering: false };
  assert.equal(conditions(offline).restartLost, true);
  assert.equal(barState({ state: offline, config: configOf() }).state, "norestart");
  // Answering again: neither says it.
  assert.equal(conditions(storeState(at4)).restartLost, false);
  assert.equal(barState({ state: storeState(at4), config: configOf() }).state, "applying");
});

test("the lines of a job that finished are kept for the bar: the dropped waiting sends", () => {
  const at = iso(T0 - 2000);
  const done = job({ state: "done", stage: 4, endedAt: at, runningSince: at, lines: ["2 waiting sends were dropped."] });
  const m = barState({ state: storeState(statusOf({ apply: done })), config: configOf(null) });
  assert.equal(m.state, "applied");
  assert.deepEqual(m.lines, ["2 waiting sends were dropped."]);
});

test("a refusal no state owns is a failure the bar can show, with its sentence", () => {
  const m = barState({ state: storeState(statusOf()), config: configOf(), refusal: { kind: "apply", code: "failed", text: "That did not work: made-up reason" } });
  assert.equal(m.state, "draft");
  assert.equal(m.failure, "That did not work: made-up reason");
  assert.equal(barState({ state: storeState(statusOf()), config: configOf() }).failure, "");
});

test("the verdict follows the same rule as the bar: exit 78 fails, no check reads Not checked", () => {
  assert.equal(checkVerdict({ exit: 78, lines: ["error: x"] }, labels).ok, false);
  assert.equal(checkVerdict({ exit: 78, lines: ["error: x"] }, labels).text, "Check failed");
  const none = checkVerdict(null, labels);
  assert.equal(none.text, "Not checked");
  assert.equal(none.checked, false);
  assert.deepEqual(none.lines, []);
});

test("a secret shows only a reference to an environment variable, nothing else", () => {
  const secretPath = ["Steps", 1, "Send", "Webhook", "Headers", 0, "Value"];
  const d = labels.draftbar.dialog;
  const rowFor = (from, to) => changeRows(configOf(draftOf({ changes: [{ path: secretPath, stepId: "s2", from, to, kind: "set" }] })), { schema, labels })[0].rows[0];
  const odd = rowFor("made-up-plain-value", { not: "a marker" });
  assert.equal(odd.running, d.set);
  assert.equal(odd.draft, d.set);
  assert.equal(rowFor(null, "${MADE_UP_KEY} and more").draft, d.set);
  assert.equal(rowFor("${MADE_UP_KEY}", "${OTHER_KEY}").draft, "${OTHER_KEY}");
  assert.equal(rowFor("${MADE_UP_KEY}", null).draft, d.notSet);
});

test("Review changes names a time zone as the Settings page's list does", () => {
  const path = ["ACARSProcessorSettings", "Timezone"];
  const draft = draftOf({ changes: [{ path, from: null, to: "America/New_York", kind: "set" }] });
  const rows = changeRows(configOf(draft), { schema, labels }).flatMap((g) => g.rows);
  assert.equal(rows.length, 1);
  assert.equal(rows[0].draft, "America/New York");
  assert.equal(valueWords("Made_Up", pathInfo(schema, labels, ["ACARSProcessorSettings", "LogFormat"]), labels), "Made_Up", "only a zone is read this way");
});
