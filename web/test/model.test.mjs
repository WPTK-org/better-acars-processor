import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { MARKS, word } from "../assets/js/ui/core.js";
import {
  OUTCOME_STATES, filteredAt, ROW_RESULTS, differs, filterReason, humanize, matches, messagesView, outcomeOptions, opStepNumber, recordRow, stepPosition, traceRow, traceTitle, uncheckedWords, upsert,
  KINDS, CONDITION_SETTINGS, conditionSummary, countsView, fieldsFor, modulesOf, moduleDef, newConditionValue, newStepValue, opsForChange, positionOf, stepBlocks, stepSummary, stepTables, stepsView, valueNote, validators,
  addedBy, addsPosition, warningFor, POSITION_ANNOTATORS, applyOpIn, mapDiff, secretBox, storedText, stepTitle, titleIn, valueParts, valueText, moduleWords,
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
    stepId: "s5", kind: "send", module: "WebHookReceiver", result: "failed", ms: 120,
    tries: [{ at: "2026-12-22T13:14:19Z", ms: 90, ok: false, status: 503, error: "service unavailable" }, { at: "2026-12-22T13:14:25Z", ms: 20, ok: true }],
  }, labels);
  assert.equal(send.title, "Send to webhook");
  assert.equal(send.tries.length, 2);
  assert.equal(send.tries[0].status, 503);
  assert.equal(send.tries[1].status, null);
});

test("a send try carries the sentence of the cause the program named, and none for a cause it did not name or this page does not know", () => {
  const words = { causes: { unreachable: "The program cannot reach the address. Check it." } };
  const send = (tries) => traceRow({ stepId: "s5", kind: "send", module: "WebHookReceiver", result: "failed", tries }, words).tries.map((t) => t.cause);
  const at = "2026-12-22T13:14:19Z";
  assert.deepEqual(
    send([{ at, ok: false, error: "a made-up line, dial tcp", cause: "unreachable" }, { at, ok: false, error: "dial tcp: made up" }, { at, ok: false, cause: "made-up" }, { at, ok: true }]),
    ["The program cannot reach the address. Check it.", "", "", ""],
  );
  assert.deepEqual(traceRow({ stepId: "s5", kind: "send", module: "WebHookReceiver", result: "failed", tries: [{ at, ok: false, cause: "unreachable" }] }, null).tries.map((t) => t.cause), [""]);
});

test("a stored address shows where it points, and any other secret or a reference shows Set", () => {
  assert.equal(storedText({ $secret: "set", host: "https://hooks.example.test" }, "Set"), "https://hooks.example.test/…");
  assert.equal(storedText({ $secret: "set", host: "http://hooks.example.test:8443" }, "Set"), "http://hooks.example.test:8443/…");
  assert.equal(storedText({ $secret: "set" }, "Set"), "Set");
  assert.equal(storedText({ $secret: "set", host: "" }, "Set"), "Set");
  assert.equal(storedText({ host: "https://hooks.example.test" }, "Set"), "Set");
  assert.equal(storedText("${HOOK}", "Set"), "Set");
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
  assert.equal(view.previewedAt, null);
  const with_ = (state) => messagesView({ messages: [], preview: { draftRev: "D1", ranAt: "2026-12-22T10:05:00Z", state } }).previewedAt;
  assert.equal(with_("done"), "2026-12-22T10:05:00Z");
  assert.equal(with_("running"), null);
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
      // A module that has a template with a hole must not fall back to its empty text, nor to its about line, when every
      // hole has a value (a kind that is skipped, or a table with no entry, would pass an equality with "" anyway).
      if (tpl && key !== "Filter.Builtin") {
        const holes = [...tpl.matchAll(/\{(\w+)\}/g)].length;
        if (holes) {
          assert.notEqual(s.summary, (labels.whenEmpty || {})[key], key + " falls back to its empty text although every value is filled");
          assert.notEqual(s.summary, moduleWords(labels, kind, module).about, key + " falls back to its about line although every value is filled");
          assert.ok(!/\{\w+\}/.test(s.summary));
        }
      }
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
  const unset = stepSummary({ Filter: { Geofence: { Zones: [{}, {}] } } }, { schema, labels, effective: null });
  assert.equal(unset.summary, g.summary, "the program takes no Mode as inside");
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

test("a Frequency in Hz is summed up in MHz, as the program reads it", () => {
  for (const [value, want] of [[136.975, "On 136.975 MHz"], [136975000, "On 136.975 MHz"], [1000000, "On 1 MHz"]]) {
    assert.equal(conditionSummary(schema, labels, "Frequency", value), want);
  }
});

test("a Builtin step names its first condition and how many more", () => {
  const s = stepSummary({ Filter: { Builtin: { HasText: true, MinTextLength: 20, TailCodes: ["N1"] } } }, { schema, labels, effective: null });
  assert.equal(s.title, "Has text and 2 more conditions");
  const two = stepSummary({ Filter: { Builtin: { TailCodes: ["N1", "N2"], MinTextLength: 20 } } }, { schema, labels, effective: null });
  assert.match(two.title, / and 1 more condition$/, "one more is one condition, not a third item of the list before it");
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

test("a new condition with a number checks something: 0 would turn it off", () => {
  for (const [name, prop] of Object.entries(schema.$defs.BuiltinFilter.properties)) {
    if (prop.type !== "integer" && prop.type !== "number") continue;
    const value = newConditionValue(prop);
    assert.ok(value > 0, name);
    assert.equal(validators(prop, labels)(value), "", name);
  }
  assert.equal(newConditionValue({ type: "boolean" }), true);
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

// ---------- Round 2: summaries, numbers, titles ----------

const sum = (step) => stepSummary(step, { schema, labels, effective: null });

test("only the words of a choice start with a small letter inside a sentence; what was typed, never", () => {
  assert.equal(sum({ Send: { Forward: { Address: "Example.test:5550", Protocol: "tcp" } } }).summary, "Forwards to Example.test:5550 over TCP");
  assert.equal(sum({ Send: { JSONLines: { Path: "Data/Out.jsonl" } } }).summary, "Appends to Data/Out.jsonl");
  assert.equal(sum({ Filter: { LLM: { UserPrompt: "Is this About Cats?" } } }).summary, "Asks a language model: Is this About Cats?");
  assert.equal(sum({ Send: { Bluesky: { Identifier: "Made.Up.test" } } }).summary, "Posts on Bluesky as Made.Up.test");
  // a choice still does
  assert.equal(sum({ Filter: { Cooldown: { Messages: 1, By: "tail", Seconds: 60 } } }).summary, "1 per tail code, every 60 seconds");
  // and a list of choices
  const parts = valueParts({ values: { "X.Y": { tail: "Tail code", flight: "Flight number" } } }, "X", "Y", {}, ["tail", "flight"]);
  assert.deepEqual(parts, { text: "Tail code, Flight number", word: true });
  assert.equal(valueParts({}, "X", "Y", {}, ["Tail", "Flight"]).word, false, "a list of typed values is not words");
});

test("every number a summary, a count or a title says is written with separators", () => {
  assert.equal(sum({ Filter: { Builtin: { MaxTextLength: 100000 } } }).summary, "Text length at most 100,000");
  assert.equal(sum({ Filter: { Builtin: { MinTextLength: 1234567 } } }).title, "Text length at least 1,234,567");
  assert.equal(valueText({}, "X", "Y", {}, 1500), "1,500");
  assert.equal(valueText({}, "X", "Y", {}, 0.25), "0.25");
  assert.equal(valueText({}, "X", "Y", {}, Array.from({ length: 1200 }, (_, i) => i)), "0, 1 and 1,198 more");
  assert.equal(sum({ Filter: { Builtin: { HasText: true, TailCodes: Array.from({ length: 2000 }, (_, i) => "N" + i), MinTextLength: 5 } } }).title, "Has text and 2 more conditions");
  const many = sum({ Filter: { Builtin: { HasText: true, MinTextLength: 5, MaxTextLength: 9, Frequency: 1, AboveSignaldB: 1, BelowSignaldB: 2, AboveDistanceNm: 3, BelowDistanceNm: 4, AboveDistanceMi: 5, BelowDistanceMi: 6, MaxAgeSeconds: 7, DuplicateWindowSeconds: 8, MaximumDecodeErrors: 9 } } });
  assert.match(many.title, /and 12 more conditions$/);
  const big = { Filter: { Builtin: Object.fromEntries(Object.keys(schema.$defs.BuiltinFilter.properties).filter((k) => schema.$defs.BuiltinFilter.properties[k].type === "boolean" && !schema.$defs.BuiltinFilter.properties[k]["x-deprecated"] && !CONDITION_SETTINGS.includes(k)).map((k) => [k, true])) } };
  assert.match(sum(big).title, /and \d+ more conditions$/);
  const step = { counts: { reached: 20000, filtered: 12345, passed: 7655 }, kinds: ["Filter"] };
  assert.deepEqual(countsView(step).map((c) => c.text), ["12,345 filtered", "7,655 passed"]);
  assert.deepEqual(countsView({ counts: { reached: 1, added: 2000, nothing: 3000 }, kinds: ["Annotate"] }).map((c) => c.text), ["2,000 added", "3,000 nothing added"]);
  assert.deepEqual(countsView({ counts: { reached: 1, sent: 4000, held: 1000, failed: 2000 }, kinds: ["Send"] }).map((c) => c.text), ["4,000 sent", "1,000 held", "2,000 failed"]);
  assert.equal(uncheckedWords(1500), "(1,500 checks not made)");
  assert.equal(valueText({ nouns: { "X.Y": "match" }, plurals: { match: "matches" } }, "X", "Y", {}, [{}]), "1 match");
  assert.equal(valueText({ nouns: { "X.Y": "match" }, plurals: { match: "matches" } }, "X", "Y", {}, [{}, {}]), "2 matches");
  assert.equal(valueText({ nouns: { "X.Y": "match" }, plurals: { match: "matches" } }, "X", "Y", {}, Object.fromEntries(Array.from({ length: 1200 }, (_, i) => ["k" + i, 1]))), "1,200 matches");
});

test("a share is shown as the number the box takes, and the hint says what the number means", () => {
  assert.equal(sum({ Filter: { Builtin: { MaximumGarbledShare: 0.25 } } }).summary, "Unreadable share at most 0.25");
  assert.match(labels.hints["BuiltinFilter.MaximumGarbledShare"], /0\.25 is a quarter of the text/);
  assert.equal(labels.percent, undefined, "one way only: the number as typed");
});

test("a filter row for a check that was not made gives the unchecked reason, with the condition's label", () => {
  const r = filterReason({ option: "MinTextLength", unchecked: true, detail: "ignored" }, labels);
  assert.equal(r.reason, labels.uncheckedReason);
  assert.equal(r.label, labels.labels["BuiltinFilter.MinTextLength"]);
  assert.equal(filterReason({ option: "Nothing", unchecked: true }, { uncheckedReason: "x" }).label, "Nothing");
  assert.equal(filterReason({ option: "MinTextLength", unchecked: false, detail: "5" }, labels).reason.includes("MinTextLength"), false);
});

test("a value that is another value's second name is shown as the first", () => {
  const f = fieldsFor({ schema, labels, def: schema.$defs.ACARSProcessorSettings, prefix: "ACARSProcessorSettings", path: ["Settings"], file: { LogLevel: "warning" }, effective: undefined, running: undefined, only: ["LogLevel"], hide: [], moduleKey: "" })[0];
  assert.equal(f.value, "warn");
  assert.ok(!f.options.some((o) => o.value === "warning"), "the second name is not offered");
});

test("applyOpIn changes a copy: set, unset, and the list ops, at any depth", () => {
  const v = { A: { B: [1, 2, 3], C: "x" }, L: [{ N: 1 }, { N: 2 }] };
  const copy = JSON.stringify(v);
  assert.deepEqual(applyOpIn(v, ["A", "C"], { op: "set", value: "y" }).A.C, "y");
  assert.equal(applyOpIn(v, ["A", "C"], { op: "unset" }).A.C, undefined);
  assert.deepEqual(applyOpIn(v, ["A", "B"], { op: "insertItem", index: 1, value: 9 }).A.B, [1, 9, 2, 3]);
  assert.deepEqual(applyOpIn(v, ["A", "B"], { op: "deleteItem", index: 0 }).A.B, [2, 3]);
  assert.deepEqual(applyOpIn(v, ["A", "B"], { op: "moveItem", from: 0, to: 2 }).A.B, [2, 3, 1]);
  assert.deepEqual(applyOpIn(v, ["L", 1, "N"], { op: "set", value: 7 }).L, [{ N: 1 }, { N: 7 }]);
  assert.deepEqual(applyOpIn(v, ["A", "B", 1], { op: "unset" }).A.B, [1, 3], "an item of a list is taken out");
  assert.deepEqual(applyOpIn(v, ["New", "Deep"], { op: "set", value: 1 }).New, { Deep: 1 });
  assert.equal(JSON.stringify(v), copy, "the value is not changed");
});

test("mapDiff: the first row owns a name, a repeat is a duplicate and is never sent", () => {
  const path = ["Steps", 0, "Send", "Webhook", "Headers"];
  assert.deepEqual(mapDiff(path, {}, [{ k: "A", v: "1" }, { k: "", v: "x" }]).ops, [{ op: "set", path: [...path, "A"], value: "1" }]);
  const dup = mapDiff(path, { A: "1" }, [{ k: "A", v: "1" }, { k: "A", v: "2" }]);
  assert.deepEqual(dup.ops, []);
  assert.deepEqual(dup.duplicates, [1]);
  const renamed = mapDiff(path, { A: "1" }, [{ k: "B", v: "1" }]);
  assert.deepEqual(renamed.ops, [{ op: "unset", path: [...path, "A"] }, { op: "set", path: [...path, "B"], value: "1" }]);
  assert.deepEqual(mapDiff(path, { A: "1" }, [{ k: "A", v: "2" }]).ops, [{ op: "set", path: [...path, "A"], value: "2" }]);
  assert.deepEqual(mapDiff(path, { A: "1" }, []).ops, [{ op: "unset", path: [...path, "A"] }]);
});

test("secretBox sends once when the box is left, and takes it back when it is emptied", () => {
  const path = ["Steps", 0, "Send", "Webhook", "Token"];
  const had = secretBox(true, path);
  assert.deepEqual(had.clear(), { ops: [], takeBack: false }, "nothing went out, nothing to take back");
  assert.deepEqual(had.leave("abc").ops, [{ op: "set", path, value: "abc" }]);
  assert.equal(had.sent, true);
  assert.deepEqual(had.leave("").ops, [{ op: "revert", path }], "a stored secret returns");
  const none = secretBox(false, path);
  none.leave("abc");
  assert.deepEqual(none.clear().ops, [{ op: "unset", path }], "a secret that was not stored is taken out");
  none.leave("abc");
  none.forget();
  assert.equal(none.sent, false);
});

// One step has one name: the Pipeline list, the trace rows and the marks all take it from stepTitle.
const titleConfig = (() => {
  const running = { rev: "r1", file: runFile, effective: null, yaml: { steps: ["a", "b", "c"] }, steps: [{ id: "s1" }, { id: "s2" }, { id: "s3" }] };
  const changed = { Steps: [{ Filter: { Builtin: { MinTextLength: 20 } } }, runFile.Steps[1], runFile.Steps[2], { Send: { MQTT: {} } }] };
  const draft = { rev: "d1", file: changed, effective: null, yaml: { steps: ["a", "b", "c", "d"] }, steps: [{ id: "s1", runningId: "s1", state: "changed" }, { id: "s2", runningId: "s2", state: "same" }, { id: "s3", runningId: "s3", state: "same" }, { id: "n1", runningId: null, state: "added" }], deletedSteps: [] };
  return { running, draft, defaults: {} };
})();

test("a trace row and the Pipeline list give the same title for the same step, on each side", () => {
  const tables = stepTables(titleConfig, { schema, labels });
  const list = stepsView({ ...titleConfig, draft: null }, { schema, labels, counts: {} });
  assert.deepEqual(list.steps.map((s) => titleIn(tables, "running", s.id)), list.steps.map((s) => s.title));
  assert.equal(titleIn(tables, "running", "s1"), "Has text");
  assert.equal(titleIn(tables, "running", "s2"), "JSON Lines file");
  assert.equal(titleIn(tables, "running", "s3"), "Webhook");
  const drafted = stepsView(titleConfig, { schema, labels, counts: {} });
  assert.deepEqual(drafted.steps.map((s) => titleIn(tables, "draft", s.id)), drafted.steps.map((s) => s.title));
  assert.equal(stepTitle(schema, labels, runFile.Steps[0]), "Has text");
});

test("a changed step has its draft title on the draft side and its running title on the running side", () => {
  const tables = stepTables(titleConfig, { schema, labels });
  assert.equal(titleIn(tables, "running", "s1"), "Has text");
  assert.equal(titleIn(tables, "draft", "s1"), "Text length at least 20");
  assert.equal(titleIn(tables, "draft", "n1"), "MQTT");
});

test("a step that is no longer in the config keeps the name the program sent", () => {
  const tables = stepTables(titleConfig, { schema, labels });
  assert.equal(titleIn(tables, "running", "s9", "Filter conditions"), "Filter conditions");
  assert.equal(titleIn(tables, "draft", "s9", "Filter conditions"), "Filter conditions");
  assert.equal(titleIn(null, "running", "s1", "Filter conditions"), "Filter conditions", "without the tables too");
  assert.equal(titleIn(stepTables(titleConfig), "running", "s1", "Filter conditions"), "Filter conditions", "tables made without the words");
});

test("a condition that needs something from a step above warns only while no step above adds it", () => {
  const key = "BuiltinFilter.BelowDistanceNm";
  assert.match(warningFor(labels, key, []), /Needs a position from an Annotate step above/);
  assert.match(warningFor(labels, key, undefined), /Needs a position/, "nothing known of the steps above: the warning stands");
  assert.equal(warningFor(labels, key, ["position"]), "", "a step above adds one: nothing to warn of");
  assert.match(warningFor(labels, "BuiltinFilter.Emergency", ["flags", "position"]), /ADS-B data/, "another condition's need is its own");
  assert.equal(warningFor(labels, "BuiltinFilter.Emergency", ["adsb"]), "");
  assert.equal(warningFor(labels, "BuiltinFilter.MinTextLength", []), "");
  // A warning that is not about a step above is never taken away.
  assert.match(warningFor(labels, "IntakeConfig.KeepPartialBlocks", ["adsb", "flags", "llm", "position", "watchlist"]), /Partial messages/);
  // Every "Needs ... above." sentence of a condition has its rule: with everything added above, none is left.
  const everything = ["adsb", "flags", "llm", "position", "watchlist"];
  const needy = Object.keys(labels.warnings).filter((k) => k.startsWith("BuiltinFilter.") && /^Needs .* above\.$/.test(labels.warnings[k]));
  assert.equal(needy.length, 13);
  for (const k of needy) {
    assert.equal(warningFor(labels, k, everything), "", k + " has a rule");
    assert.notEqual(warningFor(labels, k, []), "", k + " warns with nothing above");
  }
  assert.deepEqual([...POSITION_ANNOTATORS], ["Tar1090", "ADSB", "ADSBProviders"]);
  for (const m of ["Tar1090", "ADSB", "ADSBProviders", "AircraftDB", "Watchlist", "LLM"]) assert.ok(schema.$defs.AnnotateStep.properties[m], m + " is a module of the Annotate step");
  // What a step adds, from its Annotate modules as written.
  assert.deepEqual(addedBy(schema, { Annotate: { Tar1090: { URL: "http://127.0.0.1:1" } } }), ["adsb", "position"]);
  assert.deepEqual(addedBy(schema, { Annotate: { Tar1090: { DatabaseFlags: true } } }), ["adsb", "flags", "position"], "the database flags, when the annotator is told to add them");
  assert.deepEqual(addedBy(schema, { Annotate: { ADSBProviders: { DatabaseFlags: true } } }), ["adsb", "flags", "position"]);
  assert.deepEqual(addedBy(schema, { Annotate: { ADSB: {} } }), ["adsb", "position"]);
  assert.deepEqual(addedBy(schema, { Annotate: { AircraftDB: { Enabled: true } } }), ["flags"]);
  assert.deepEqual(addedBy(schema, { Annotate: { AircraftDB: { Enabled: false } } }), [], "a switched-off annotator adds nothing");
  assert.deepEqual(addedBy(schema, { Annotate: { Watchlist: {}, LLM: {} } }), ["llm", "watchlist"]);
  assert.deepEqual(addedBy(schema, { Annotate: { Tar1090: { SelectedFields: ["Tar1090Annotator.Category"] } } }), [], "only some fields are passed on: the one a condition needs may not be among them");
  assert.deepEqual(addedBy(schema, { Annotate: { Tar1090: { SelectedFields: [] } } }), ["adsb", "position"]);
  assert.deepEqual(addedBy(schema, { Annotate: { Airline: {} } }), []);
  assert.deepEqual(addedBy(schema, { Filter: { Builtin: { HasText: true } } }), []);
  assert.deepEqual(addedBy(schema, { Filter: { LLM: {} } }), [], "a language model filter adds no number");
  assert.equal(addsPosition(schema, { Annotate: { ADSBProviders: {} } }), true);
  assert.equal(addsPosition(schema, { Annotate: { Tar1090: { Enabled: false } } }), false);
  // In the Pipeline list: each step knows what the steps ABOVE it add (not itself, not one below).
  const file = { Steps: [{ Filter: { Builtin: { BelowDistanceNm: 50 } } }, { Annotate: { Tar1090: {} } }, { Filter: { Builtin: { BelowDistanceNm: 50, Military: true } } }, { Annotate: { AircraftDB: { Enabled: true } } }, { Send: { JSONLines: { Path: "./x.jsonl" } } }] };
  const run = { rev: "r", file, effective: null, yaml: { steps: ["a", "b", "c", "d", "e"] }, steps: ["s1", "s2", "s3", "s4", "s5"].map((id) => ({ id })) };
  const view = stepsView({ running: run, draft: null, defaults: {} }, { schema, labels, counts: {} });
  assert.deepEqual(view.steps.map((s) => s.addedAbove), [[], [], ["adsb", "position"], ["adsb", "position"], ["adsb", "flags", "position"]]);
  // And in the form of a condition: the field carries the warning or not.
  const field = (name, addedAbove) => fieldsFor({ schema, labels, def: schema.$defs.BuiltinFilter, prefix: "BuiltinFilter", path: ["Steps", 2, "Filter", "Builtin"], file: file.Steps[2].Filter.Builtin, only: [name], hide: [], moduleKey: "Filter.Builtin", addedAbove })[0];
  assert.match(field("BelowDistanceNm", []).warning, /Needs a position/);
  assert.equal(field("BelowDistanceNm", view.steps[2].addedAbove).warning, "");
  assert.match(field("Military", view.steps[2].addedAbove).warning, /Needs database flags/, "tar1090 above adds a position, and no flags until it is told to");
  assert.equal(field("Military", view.steps[4].addedAbove).warning, "");
});

test("opStepNumber is the number the op was made for, from its path or its index", () => {
  assert.equal(opStepNumber({ op: "set", path: ["Steps", 2, "A"] }), 3);
  assert.equal(opStepNumber({ op: "moveStep", from: 4, to: 0 }), 5);
  assert.equal(opStepNumber({ op: "deleteStep", index: 0 }), 1);
  assert.equal(opStepNumber({ op: "insertStep", index: 6 }), 7);
  assert.equal(opStepNumber({ op: "set", path: ["Digest", "Send"] }), 0);
});

test("the title and the line of a step say what turns it around, and leave out a condition that 0 turns off", () => {
  const said = (filter) => {
    const s = stepSummary({ Filter: filter }, { schema, labels, effective: null });
    return [s.title, s.summary];
  };
  const both = (text) => [text, text];
  assert.deepEqual(said({ Builtin: { HasText: true } }), both("Has text"));
  assert.deepEqual(said({ Builtin: { HasText: true, Invert: true } }), both("Inverted: Has text"));
  assert.deepEqual(said({ Builtin: { HasText: true, InvertResult: true } }), both("Result inverted: Has text"));
  assert.deepEqual(said({ Builtin: { HasText: true, Invert: true, InvertResult: true } }), both("Inverted, result inverted: Has text"));
  assert.deepEqual(said({ LLM: { UserPrompt: "catering", Invert: true } }), ["Inverted: Language model", "Inverted: Asks a language model: catering"]);
  assert.deepEqual(said({ LLM: { UserPrompt: "catering" } }), ["Language model", "Asks a language model: catering"]);

  assert.deepEqual(said({ Builtin: { HasText: true, MaxTextLength: 0 } }), both("Has text"), "0 is off");
  assert.deepEqual(said({ Builtin: { LLMProcessedNumberAbove: 0 } }), both(labels.whenEmpty["Filter.Builtin"]));
  assert.deepEqual(said({ Builtin: { AboveSignaldB: 0 } }), both("Signal at least 0 dB"), "0 is a signal level");
  assert.deepEqual(said({ Builtin: { MaximumDecodeErrors: 0 } }), both("At most 0 decoder corrections"), "and a number of corrections");
});

test("the hint of every number that the program takes as off at 0 says so", () => {
  const props = schema.$defs.BuiltinFilter.properties;
  const off = Object.keys(props).filter((k) => /\(0: off\)/.test(props[k].description || ""));
  assert.ok(off.length > 5);
  for (const k of off) assert.match(labels.hints["BuiltinFilter." + k], /0 is off/, k);
});

test("the reason a condition gives fits a condition that is off as well as one that is on", () => {
  for (const option of ["FromGroundStation", "FromAircraft", "FreetextTermPresent"]) {
    const text = filterReason({ option }, labels).reason;
    assert.match(text, /not (as|the one) wanted$/, option);
    assert.doesNotMatch(text, /ground station|aircraft|^No /i, option);
  }
});
