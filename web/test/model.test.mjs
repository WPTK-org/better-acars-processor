import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { MARKS, word } from "../assets/js/ui/core.js";
import {
  OUTCOME_STATES, filteredAt, ROW_RESULTS, differs, filterReason, humanize, matches, messagesView, outcomeOptions, recordRow, stepPosition, traceRow, traceTitle, uncheckedWords, upsert,
  KINDS, CONDITION_SETTINGS, conditionSummary, countsView, fieldsFor, modulesOf, moduleDef, newStepValue, opsForChange, positionOf, stepBlocks, stepSummary, stepTables, stepsView, valueNote, validators,
} from "../assets/js/model.js";

const schema = JSON.parse(readFileSync(new URL("../../schema.json", import.meta.url), "utf8"));
const labels = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8"));

// All made up, in the shapes the API sends.
const base = {
  id: "m1", runId: 1, seq: 1, at: "2026-12-22T13:14:19Z", processedAt: "2026-12-22T13:14:20Z", source: "", link: "ACARS", freq: 131.55, level: null,
  tail: "N00001", flight: "XX0001", hex: "", label: "H1", sublabel: "", blockId: "3", msgNo: "M01A", from: "Aircraft", station: "TEST", type: "B737", operator: "Made Up Air",
  text: "MADE UP TEXT", tookMs: 3, dist: null, outcome: { state: "sent" }, trace: [],
};
const rec = (over) => ({ ...base, ...over });

test("a record becomes a row with its outcome, type, operator and no level", () => {
  const r = recordRow(rec({ outcome: { state: "filtered", stepId: "s2", option: "MinTextLength", detail: "shorter than 20 characters" } }));
  assert.equal(r.outcome.key, "filtered");
  assert.equal(r.outcome.stepId, "s2");
  assert.equal(r.type, "B737");
  assert.equal(r.operator, "Made Up Air");
  assert.equal(r.level, null);
  assert.equal(r.dist, null);
  assert.equal(r.n, 1);
});

test("a record the preview did not cover is not previewed; one it covered has a draft outcome", () => {
  assert.equal(recordRow(rec()).draftMark, "notpreviewed");
  assert.equal(recordRow(rec()).draft, null);
  const r = recordRow(rec({ draft: { outcome: { state: "filtered", stepId: "n1" }, trace: [] }, change: "nolonger" }));
  assert.equal(r.draftMark, "");
  assert.equal(r.draft.outcome.key, "wouldfilter");
  assert.equal(differs(r), true);
  assert.equal(differs(recordRow(rec({ draft: { outcome: { state: "sent" }, trace: [] }, change: "same" }))), false);
});

test("unchecked steps are counted and worded", () => {
  const r = recordRow(rec({ outcome: { state: "wouldsend", unchecked: ["s1"] } }));
  assert.equal(r.outcome.unchecked, 1);
  assert.equal(uncheckedWords(1), "(1 check not made)");
  assert.equal(uncheckedWords(3), "(3 checks not made)");
  assert.equal(uncheckedWords(0), "");
});

test("a trace row of each kind, with notreached and unchecked", () => {
  const filtered = traceRow({ stepId: "s2", kind: "filter", module: "BuiltinFilter", result: "filtered", ms: 0.2, option: "MinTextLength", detail: "shorter than 20 characters", inverted: true }, labels);
  assert.equal(filtered.pos, 2);
  assert.equal(filtered.title, "Filter conditions");
  assert.equal(filtered.markKey, "filtered");
  assert.equal(filtered.reason, "Text is shorter than the minimum");
  assert.deepEqual(filtered.notes, ["The condition is inverted."]);

  const unchecked = traceRow({ stepId: "s1", kind: "filter", module: "LLMFilter", result: "passed", ms: null, unchecked: true }, labels);
  assert.equal(unchecked.markKey, "notchecked");
  assert.equal(unchecked.ms, null);

  const notreached = traceRow({ stepId: "s3", kind: "filter", module: "BuiltinFilter", result: "notreached", ms: null }, labels);
  assert.equal(notreached.markKey, "notreached");
  assert.equal(notreached.reason, "");
  const skipped = traceRow({ stepId: "s3", kind: "filter", module: "BuiltinFilter", result: "notreached", skipped: true }, labels);
  assert.equal(skipped.markKey, "skipped");

  const failed = traceRow({ stepId: "s4", kind: "annotate", module: "Tar1090Annotator", result: "failed", detail: "the lookup timed out" }, labels);
  assert.equal(failed.markKey, "failed");
  assert.equal(failed.reason, "The lookup timed out");
  assert.equal(failed.title, "Annotate tar1090");

  const added = traceRow({ stepId: "s4", kind: "annotate", module: "Tar1090Annotator", result: "added", fields: [["Tar1090Link", "http://example.invalid/x"]], links: ["http://example.invalid/x"] }, labels);
  assert.equal(added.fields.length, 1);
  assert.equal(added.links.length, 1);

  const send = traceRow({
    stepId: "s5", kind: "send", module: "WebHookReceiver", result: "failed", ms: 120, receiver: "made-up",
    tries: [{ at: "2026-12-22T13:14:19Z", ms: 90, ok: false, status: 503, error: "service unavailable" }, { at: "2026-12-22T13:14:25Z", ms: 20, ok: true }],
  }, labels);
  assert.equal(send.title, "Send to webhook");
  assert.equal(send.tries.length, 2);
  assert.equal(send.tries[0].status, 503);
  assert.equal(send.tries[1].status, null);
});

test("a reason uses the labels.json template, then the condition's label, and never the option's key", () => {
  const row = { option: "MinTextLength", detail: "shorter than 20 characters" };
  assert.deepEqual(filterReason(row, { reasons: { MinTextLength: "{detail}" } }), { label: "", reason: "Shorter than 20 characters" });
  // a template with a hole that cannot be filled is not used
  assert.equal(filterReason(row, { reasons: { MinTextLength: "Needs {value}" } }).label, "Min text length");
  assert.deepEqual(filterReason(row, { labels: { "BuiltinFilter.MinTextLength": "Text at least (characters)" } }), { label: "Text at least (characters)", reason: "Shorter than 20 characters" });
  const fallback = filterReason(row, null);
  assert.equal(fallback.label, "Min text length");
  assert.ok(!fallback.label.includes("MinTextLength"));
  assert.equal(humanize("AboveDistanceNm"), "Above distance nm");
});

test("every API state has a word and an icon", () => {
  const sprite = readFileSync(new URL("../assets/icons.svg", import.meta.url), "utf8");
  const icons = new Set([...sprite.matchAll(/<symbol id="i-([a-z0-9-]+)"/g)].map((m) => m[1]));
  // the states written out from the plan's API contract, not taken from model.js
  const contract = ["sent", "filtered", "failed", "held", "waiting", "finished", "wouldsend", "passed", "added", "nothing", "skipped", "applied", "killed", "refused", "notreached"];
  const keys = new Set([...contract, ...OUTCOME_STATES, "wouldsend", "wouldfilter", "newly", "nolonger", "same", "notpreviewed", "notchecked", "skipped"]);
  for (const list of Object.values(ROW_RESULTS)) for (const k of list) keys.add(k);
  for (const k of keys) {
    const m = MARKS[k];
    assert.ok(m, `MARKS has no entry for ${k}`);
    assert.ok(m.word && m.word.length > 0, `${k} has no word`);
    assert.ok(m.icon, `${k} has no icon (colour alone is not enough)`);
    assert.ok(icons.has(m.icon), `${k} names icon ${m.icon}, which icons.svg does not have`);
  }
  for (const [k, m] of Object.entries(MARKS)) assert.ok(!/tower/i.test(m.word), `${k} says Tower`);
  assert.equal(word("finished"), "Passed all steps");
  assert.equal(word("unknownthing"), "unknownthing");
});

test("titles and positions", () => {
  assert.equal(stepPosition("s12"), 12);
  assert.equal(stepPosition("n3"), 0);
  assert.equal(traceTitle({ kind: "redact", module: "RedactStep" }, labels), "Redact");
  assert.equal(traceTitle({ kind: "send", module: "JSONLinesReceiver" }, labels), "Send to JSON lines");
  assert.equal(traceTitle({ kind: "send", module: "BlueskyReceiver" }, labels), "Send to Bluesky");
});

test("the list is newest first, and the filter lists the states that exist", () => {
  const view = messagesView({ kept: 3, keptAttention: 1, attentionCap: 100, total: 10, since: "2026-12-22T10:00:00Z", messages: [rec({ id: "m2" }), rec({ id: "m9", outcome: { state: "held" } }), rec({ id: "m5", outcome: { state: "failed" } })] });
  assert.deepEqual(view.rows.map((r) => r.id), ["m9", "m5", "m2"]);
  assert.deepEqual(outcomeOptions(view.rows).map((o) => o.key), ["all", "sent", "failed", "held"]);
  assert.equal(outcomeOptions(view.rows)[0].count, 3);
});

test("search matches the tail, the flight and the text; the filter an outcome", () => {
  const r = recordRow(rec({ outcome: { state: "held" } }));
  assert.ok(matches(r, "n00001", "all"));
  assert.ok(matches(r, "xx0001", "held"));
  assert.ok(matches(r, "made up", "all"));
  assert.ok(!matches(r, "zzz", "all"));
  assert.ok(!matches(r, "", "sent"));
});

test("an old held message stays listed after 300 newer ones", () => {
  let rows = [recordRow(rec({ id: "m1", outcome: { state: "held" } }))];
  for (let i = 2; i <= 301; i++) rows = upsert(rows, recordRow(rec({ id: "m" + i })));
  assert.ok(rows.some((r) => r.id === "m1"), "the held message is still there");
  assert.equal(rows[0].id, "m301");
  assert.equal(rows.length, 201); // the newest 200 and the one held message
  // an update of a record replaces it in place
  rows = upsert(rows, recordRow(rec({ id: "m301", outcome: { state: "failed" } })));
  assert.equal(rows.filter((r) => r.id === "m301").length, 1);
  assert.equal(rows[0].outcome.key, "failed");
});

test("no outcome word says Tower", () => {
  assert.ok(!/tower/i.test(JSON.stringify(MARKS)));
});

// ---------- The steps part ----------

// A property name is CamelCase with a second capital or a digit; no sentence the page writes may hold one.
const KEY_NAME = /\b[A-Z][a-z]+[A-Z0-9][A-Za-z0-9]*\b/;
const knownWord = (t) => t.replace(/\b(OpenAI|ADSBdb|JSON)\b/g, "");

function sample(prop) {
  if (prop.type === "boolean") return true;
  if (prop.type === "array") return ["AA1", "BB2", "CC3"];
  if (prop.type === "object") return { Count: 1, Terms: ["x"] };
  if (prop.type === "integer" || prop.type === "number") return 5;
  return "made-up";
}

test("a made-up step for every module gives a title and a summary with no key name", () => {
  for (const kind of KINDS) {
    for (const module of kind === "Redact" ? [null] : modulesOf(schema, kind)) {
      const key = kind === "Redact" ? "Redact" : kind + "." + module;
      const def = moduleDef(schema, kind, module);
      // every {name} the module's summary uses gets a value, so a misspelt placeholder or a key name that leaks shows
      const tpl = (labels.summary || {})[key];
      const filled = {};
      for (const name of tpl ? [...tpl.matchAll(/\{(\w+)\}/g)].map((m) => m[1]) : []) {
        assert.ok(def.def.properties[name], key + " summary names " + name + ", which the schema does not have");
        filled[name] = sample(def.def.properties[name]);
      }
      const step = kind === "Redact" ? { Redact: filled } : { [kind]: { [module]: filled } };
      const s = stepSummary(step, { schema, labels, effective: null });
      assert.ok(s.title, kind + " " + module + " has a title");
      assert.ok(s.summary, kind + " " + module + " has a summary");
      if (tpl && key !== "Filter.Builtin") assert.notEqual(s.summary, (labels.whenEmpty || {})[key] || "", key + " falls back to its empty text although every value is filled");
      assert.equal(KEY_NAME.test(knownWord(s.title + " " + s.summary)), false, s.title + " | " + s.summary);
      assert.ok(!/\{\w+\}/.test(s.summary), key + " leaves a placeholder: " + s.summary);
    }
  }
});

test("a value read inside a sentence starts with a small letter", () => {
  const s = stepSummary({ Filter: { Cooldown: { Messages: 1, By: "tail", Seconds: 60 } } }, { schema, labels, effective: null });
  assert.equal(s.summary, "1 per tail code, every 60 seconds");
  const r = stepSummary({ Redact: { Identifiers: "remove", Text: "mask" } }, { schema, labels, effective: null });
  assert.equal(r.summary, "Identifiers: take out; text: mask what looks personal");
  const g = stepSummary({ Filter: { Geofence: { Mode: "inside", Zones: [{}, {}] } } }, { schema, labels, effective: null });
  assert.equal(g.summary, "Inside a zone (aircraft): 2 zones");
});

test("every Builtin condition gives a summary with no key name, on and off", () => {
  const props = schema.$defs.BuiltinFilter.properties;
  for (const [key, prop] of Object.entries(props)) {
    if (prop["x-deprecated"] || CONDITION_SETTINGS.includes(key)) continue;
    const text = conditionSummary(schema, labels, key, sample(prop));
    assert.ok(text.length > 2, key);
    assert.equal(KEY_NAME.test(knownWord(text)), false, key + ": " + text);
    const step = stepSummary({ Filter: { Builtin: { [key]: sample(prop) } } }, { schema, labels, effective: null });
    assert.ok(step.title && !KEY_NAME.test(knownWord(step.title + " " + step.summary)), key);
    if (prop.type === "boolean") assert.ok(conditionSummary(schema, labels, key, false).length > 2, key + " off");
  }
});

test("a Builtin step names its first condition and how many more", () => {
  const s = stepSummary({ Filter: { Builtin: { HasText: true, MinTextLength: 20, TailCodes: ["N1"] } } }, { schema, labels, effective: null });
  assert.equal(s.title, "Has text and 2 more");
  assert.match(s.summary, /Text length at least 20/);
});

test("fieldsFor lists every module's settings in a made-up fragment, with the file's value over the default", () => {
  const frag = {
    $defs: {
      Demo: { type: "object", properties: { Enabled: { type: "boolean" }, Url: { type: "string", "x-sendsto": true }, Token: { type: "string", "x-secret": true }, Retries: { type: "integer", minimum: 0, default: 3 }, Mode: { type: "string", enum: ["a", "b"] }, Names: { type: "array", items: { type: "string" } } } },
    },
  };
  const lab = { labels: { "Demo.Url": "Address", "Demo.Retries": "Tries", "Demo.Mode": "Mode", "Demo.Names": "Names", "Demo.Token": "Token", "Demo.Enabled": "On" }, hints: {}, values: {}, order: {}, last: [], hide: { "Send.Demo": ["Enabled"] } };
  const fields = fieldsFor({ schema: frag, labels: lab, def: frag.$defs.Demo, prefix: "Demo", path: ["Steps", 0, "Send", "Demo"], file: { Url: "http://x.test" }, effective: { Retries: 0, Token: { $secret: "set" } }, moduleKey: "Send.Demo" });
  assert.deepEqual(fields.map((f) => f.key), ["Url", "Token", "Retries", "Mode", "Names"]);
  const by = Object.fromEntries(fields.map((f) => [f.key, f]));
  assert.equal(by.Url.value, "http://x.test");
  assert.equal(by.Url.written, true);
  assert.equal(by.Url.sendsto, true);
  assert.equal(by.Retries.value, 3);
  assert.equal(by.Retries.written, false);
  assert.equal(by.Token.secretSet, true);
  assert.equal(by.Mode.control, "select");
  assert.equal(by.Names.control, "list");
});

test("fieldsFor covers every non-deprecated property of every module of the real schema", () => {
  for (const kind of KINDS) {
    for (const module of kind === "Redact" ? [null] : modulesOf(schema, kind)) {
      const m = moduleDef(schema, kind, module);
      const fields = fieldsFor({ schema, labels, def: m.def, prefix: m.name, path: ["Steps", 0, kind], file: {}, effective: {}, moduleKey: kind === "Redact" ? "Redact" : kind + "." + module, hide: ["Enabled"] });
      const wanted = Object.entries(m.def.properties || {}).filter(([k, p]) => !p["x-deprecated"] && k !== "Enabled").map(([k]) => k).sort();
      assert.deepEqual(fields.map((f) => f.key).sort(), wanted, kind + " " + module);
      for (const f of fields) assert.ok(f.label && !KEY_NAME.test(knownWord(f.label)), f.labelKey + ": " + f.label);
    }
  }
});

test("Redact is options-only: its fields sit directly under Redact", () => {
  const m = moduleDef(schema, "Redact", null);
  assert.equal(m.def["x-options-only"], true);
  const fields = fieldsFor({ schema, labels, def: m.def, prefix: m.name, path: ["Steps", 1, "Redact"], file: { Identifiers: "hash" }, effective: {}, moduleKey: "Redact" });
  assert.deepEqual(fields.find((f) => f.key === "Identifiers").path, ["Steps", 1, "Redact", "Identifiers"]);
  assert.deepEqual(stepBlocks(schema, { Redact: {} }).map((b) => b.path), [["Redact"]]);
});

test("a number past its limit gives a sentence and no op", () => {
  const prop = schema.$defs.BuiltinFilter.properties.PreviousMessageSimilarity.properties.Similarity;
  const f = { prop, control: "number", path: ["Steps", 0, "Filter", "Builtin", "PreviousMessageSimilarity", "Similarity"], written: true };
  const bad = opsForChange(f, "1.5", labels);
  assert.ok(bad.error && !bad.ops, JSON.stringify(bad));
  assert.equal(KEY_NAME.test(bad.error), false);
  assert.ok(opsForChange(f, "0", labels).error);
  assert.ok(opsForChange(f, "abc", labels).error);
  const ok = opsForChange(f, "0.8", labels);
  assert.deepEqual(ok.ops, [{ op: "set", path: f.path, value: 0.8 }]);
  assert.deepEqual(opsForChange(f, "", labels).ops, [{ op: "unset", path: f.path }]);
});

test("validators come from the schema keywords", () => {
  const v = validators({ type: "integer", minimum: 1 }, labels);
  assert.equal(v("3"), "");
  assert.ok(v("0"));
  assert.ok(v("1.5"));
  assert.ok(validators({ type: "string", enum: ["a"] }, labels)("b"));
  assert.ok(validators({ type: "string", pattern: "^[a-z]+$" }, labels)("A1"));
  assert.equal(validators({ type: "string", pattern: "^[a-z]+$" }, labels)("abc"), "");
});

const runFile = { Steps: [{ Filter: { Builtin: { HasText: true } } }, { Send: { JSONLines: { Path: "a.jsonl" } } }, { Send: { Webhook: { URL: "http://x.test" } } }] };
const runView = { rev: "r1", file: runFile, effective: null, yaml: { steps: ["a", "b", "c"] }, steps: [{ id: "s1" }, { id: "s2" }, { id: "s3" }] };
const countsOf = { s1: { reached: 10, passed: 6, filtered: 4 }, s2: { reached: 6, sent: 5, failed: 1 }, s3: { reached: 5, sent: 5 } };

test("step ids and counts follow a step that moved, are missing for a new one, and drop a deleted one", () => {
  const moved = { Steps: [runFile.Steps[1], runFile.Steps[0], runFile.Steps[2], { Send: { MQTT: {} } }] };
  const draft = { rev: "d1", file: moved, effective: null, yaml: { steps: ["b", "a", "c", "n"] }, steps: [{ id: "s2", runningId: "s2", state: "moved" }, { id: "s1", runningId: "s1", state: "moved" }, { id: "s3", runningId: "s3", state: "same" }, { id: "n1", runningId: null, state: "added" }], deletedSteps: [] };
  const v = stepsView({ running: runView, draft, defaults: {} }, { schema, labels, counts: countsOf });
  assert.deepEqual(v.steps.map((s) => s.id), ["s2", "s1", "s3", "n1"]);
  assert.equal(v.steps[0].pos, 1);
  assert.equal(v.byRunningId.s2.pos, 1);
  assert.equal(v.byRunningId.s1.pos, 2);
  assert.equal(v.steps[0].counts.sent, 5);
  assert.equal(v.steps[1].counts.filtered, 4);
  assert.equal(v.steps[3].counts, null);
  assert.equal(v.steps[3].isNew, true);
  assert.deepEqual(countsView(v.steps[3]), []);
  assert.ok(countsView(v.steps[0]).some((c) => /5 sent/.test(c.text)));
  // delete s2 and the rest keep their ids and counts
  const left = { rev: "d2", file: { Steps: [runFile.Steps[0], runFile.Steps[2]] }, effective: null, yaml: { steps: ["a", "c"] }, steps: [{ id: "s1", runningId: "s1", state: "same" }, { id: "s3", runningId: "s3", state: "same" }], deletedSteps: ["s2"] };
  const w = stepsView({ running: runView, draft: left, defaults: {} }, { schema, labels, counts: countsOf });
  assert.deepEqual(w.steps.map((s) => [s.id, s.pos]), [["s1", 1], ["s3", 2]]);
  assert.equal(w.deleted.length, 1);
  assert.equal(w.deleted[0].id, "s2");
  assert.equal(w.steps[1].counts.sent, 5);
  // no draft: the running steps with their counts
  const r = stepsView({ running: runView, draft: null, defaults: {} }, { schema, labels, counts: countsOf });
  assert.deepEqual(r.steps.map((s) => s.id), ["s1", "s2", "s3"]);
  assert.equal(r.steps[0].counts.reached, 10);
});

test("a trace row's step name follows the step to its new place", () => {
  const moved = { Steps: [runFile.Steps[1], runFile.Steps[0], runFile.Steps[2]] };
  const draft = { rev: "d1", file: moved, effective: null, yaml: { steps: ["b", "a", "c"] }, steps: [{ id: "s2", runningId: "s2", state: "moved" }, { id: "s1", runningId: "s1", state: "moved" }, { id: "s3", runningId: "s3", state: "same" }], deletedSteps: [] };
  const v = stepsView({ running: runView, draft, defaults: {} }, { schema, labels, counts: {} });
  assert.match(v.byRunningId.s2.title, /JSON Lines file/);
  assert.equal(v.byRunningId.s2.pos, 1);
});

test("a new step carries what the file needs, and Redact has no module", () => {
  assert.deepEqual(newStepValue(schema, labels, "Send", "Webhook"), { Send: { Webhook: {} } });
  assert.deepEqual(newStepValue(schema, labels, "Redact", "Redact"), { Redact: { Enabled: true } });
  assert.deepEqual(newStepValue(schema, labels, "Annotate", "FAA"), { Annotate: { FAA: { Enabled: true } } });
});

test("a value note matches an exact value, or a pattern in any case, and respects its condition", () => {
  const notes = {
    valueNotes: { "LLMFilter.Provider": { "openclaw": { kind: "warning", text: "WARN" } }, "LLMFilter.Model": { "^(?i)(openclaw([/:].*)?|agent:.+)$": { kind: "warning", text: "WARN", when: { Provider: "unset" } } } },
  };
  const get = (v) => (name) => (name === "Provider" ? v : undefined);
  assert.equal(valueNote(notes, "LLMFilter", "Provider", "openclaw", get("")).text, "WARN");
  assert.equal(valueNote(notes, "LLMFilter", "Provider", "other", get("")), null);
  for (const v of ["openclaw", "OpenClaw/x", "openclaw:x", "Agent:x"]) assert.equal(valueNote(notes, "LLMFilter", "Model", v, get("")).text, "WARN", v);
  assert.equal(valueNote(notes, "LLMFilter", "Model", "openclaw", get("openai")), null);
  assert.equal(valueNote(notes, "LLMFilter", "Model", "gpt-x", get("")), null);
});

test("the labels carry the OpenClaw note for both language-model blocks", () => {
  for (const def of ["LLMFilter", "LLMAnnotator"]) {
    assert.ok(valueNote(labels, def, "Provider", "openclaw", () => ""), def);
    assert.ok(valueNote(labels, def, "Model", "agent:x", () => ""), def);
    assert.equal(valueNote(labels, def, "Model", "agent:x", (n) => (n === "Provider" ? "openai" : "")), null, def);
  }
});

test("a template that fills to nothing falls back to the condition's label", () => {
  const row = { option: "MinTextLength", detail: "" };
  assert.deepEqual(filterReason(row, { reasons: { MinTextLength: "{detail}" } }), { label: "Min text length", reason: "" });
});

test("the filter has an option for every state a row can carry", () => {
  // the states of the API's Outcome, from the plan's contract
  const api = ["sent", "filtered", "failed", "held", "waiting", "finished", "wouldsend"];
  const rows = api.map((state, i) => recordRow(rec({ id: "m" + (i + 1), outcome: { state } })));
  assert.deepEqual(outcomeOptions(rows).map((o) => o.key), ["all", ...api]);
  // a state this page does not know still gets an option
  assert.ok(outcomeOptions([recordRow(rec({ outcome: { state: "paused" } }))]).some((o) => o.key === "paused"));
});

test("a filtered mark names the step of the running outcome only", () => {
  const run = (state, stepId) => ({ key: state, stepId });
  assert.equal(filteredAt(run("filtered", "s3"), "running"), 3);
  assert.equal(filteredAt(run("filtered", "n1"), "running"), 0);
  assert.equal(filteredAt(run("wouldfilter", "s2"), "draft"), 0);
  assert.equal(filteredAt(run("sent", "s2"), "running"), 0);
});

test("a draft step has a place in its own list: a moved, an added and a deleted step", () => {
  const config = {
    running: { steps: [{ id: "s1" }, { id: "s2" }, { id: "s3" }] },
    // s3 was deleted, s2 moved to the front, n1 was added at the end
    draft: { steps: [{ id: "s2", runningId: "s2" }, { id: "s1", runningId: "s1" }, { id: "n1" }] },
  };
  const t = stepTables(config);
  assert.equal(positionOf(t, "running", "s2"), 2);
  assert.equal(positionOf(t, "draft", "s2"), 1, "the moved step sits first in the draft");
  assert.equal(positionOf(t, "draft", "n1"), 3, "a step added in the draft has a place");
  assert.equal(positionOf(t, "draft", "s3"), 0, "a deleted step has none in the draft");
  assert.equal(positionOf(t, "running", "s3"), 3);
  assert.equal(filteredAt({ key: "wouldfilter", stepId: "n1" }, "draft", t), 3);
  assert.equal(filteredAt({ key: "filtered", stepId: "s2" }, "running", t), 2);
  assert.equal(filteredAt({ key: "wouldfilter", stepId: "s2" }, "draft"), 0, "without the tables a draft step has no place");
  assert.equal(positionOf(null, "running", "s4"), 4, "without the tables a running id gives its number");
});
