import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { MARKS, word } from "../assets/js/ui/core.js";
import {
  OUTCOME_STATES, filteredAt, ROW_RESULTS, differs, filterReason, humanize, matches, messagesView, outcomeOptions, recordRow, stepPosition, traceRow, traceTitle, uncheckedWords, upsert,
} from "../assets/js/model.js";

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
  const filtered = traceRow({ stepId: "s2", kind: "filter", module: "BuiltinFilter", result: "filtered", ms: 0.2, option: "MinTextLength", detail: "shorter than 20 characters", inverted: true });
  assert.equal(filtered.pos, 2);
  assert.equal(filtered.title, "Filter conditions");
  assert.equal(filtered.markKey, "filtered");
  assert.equal(filtered.reason, "Shorter than 20 characters");
  assert.deepEqual(filtered.notes, ["The condition is inverted."]);

  const unchecked = traceRow({ stepId: "s1", kind: "filter", module: "LLMFilter", result: "passed", ms: null, unchecked: true });
  assert.equal(unchecked.markKey, "notchecked");
  assert.equal(unchecked.ms, null);

  const notreached = traceRow({ stepId: "s3", kind: "filter", module: "BuiltinFilter", result: "notreached", ms: null });
  assert.equal(notreached.markKey, "notreached");
  assert.equal(notreached.reason, "");
  const skipped = traceRow({ stepId: "s3", kind: "filter", module: "BuiltinFilter", result: "notreached", skipped: true });
  assert.equal(skipped.markKey, "skipped");

  const failed = traceRow({ stepId: "s4", kind: "annotate", module: "Tar1090Annotator", result: "failed", detail: "the lookup timed out" });
  assert.equal(failed.markKey, "failed");
  assert.equal(failed.reason, "The lookup timed out");
  assert.equal(failed.title, "Annotate tar1090");

  const added = traceRow({ stepId: "s4", kind: "annotate", module: "Tar1090Annotator", result: "added", fields: [["Tar1090Link", "http://example.invalid/x"]], links: ["http://example.invalid/x"] });
  assert.equal(added.fields.length, 1);
  assert.equal(added.links.length, 1);

  const send = traceRow({
    stepId: "s5", kind: "send", module: "WebHookReceiver", result: "failed", ms: 120, receiver: "made-up",
    tries: [{ at: "2026-12-22T13:14:19Z", ms: 90, ok: false, status: 503, error: "service unavailable" }, { at: "2026-12-22T13:14:25Z", ms: 20, ok: true }],
  });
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
  assert.deepEqual(filterReason(row, { labels: { MinTextLength: "Text at least (characters)" } }), { label: "Text at least (characters)", reason: "Shorter than 20 characters" });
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
  assert.equal(traceTitle({ kind: "redact", module: "RedactStep" }), "Redact");
  assert.equal(traceTitle({ kind: "send", module: "JSONLinesReceiver" }), "Send to JSON lines");
  assert.equal(traceTitle({ kind: "send", module: "BlueskyReceiver" }), "Send to bluesky");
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
