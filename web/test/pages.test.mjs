// The page scripts themselves (page.mjs): what a person does on a page, what goes to the program, and what the page then
// says. Made-up data only.

import test from "node:test";
import assert from "node:assert/strict";
import { flat, type } from "./dom.mjs";
import { openPage, program, settled, until } from "./page.mjs";

// ---------- Messages ----------

const hasText = { Filter: { Builtin: { HasText: true } } };
const longEnough = { Filter: { Builtin: { MinTextLength: 20 } } };
const near = { Filter: { Builtin: { BelowDistanceNm: 50 } } };
const passed = (id) => ({ stepId: id, kind: "filter", module: "BuiltinFilter", result: "passed" });
const filtered = (id, option) => ({ stepId: id, kind: "filter", module: "BuiltinFilter", result: "filtered", option });
/** A record of a run that filtered the message at its second step. */
const record = (n, runId, trace = [passed("s1"), filtered("s2", "MinTextLength")]) => ({
  id: "m" + n, runId, seq: n, at: "2026-12-23T11:00:00Z", processedAt: "2026-12-23T11:00:00Z", source: "ACARS", tail: "N999ZZ", flight: "ZZ0001", label: "H1", text: "MADE UP", tookMs: 1,
  outcome: { state: "filtered", stepId: "s2" }, trace,
});
const names = (page) => page.document.querySelectorAll(".m-panel .ui-trace-name").map((x) => x.textContent + (x.tagName === "A" ? " -> " + x.getAttribute("href") : ""));
const mark = (page, id) => flat(page.document.querySelector('tr[data-id="' + id + '"] .ui-mark-wrap') || page.document.querySelector('tr[data-id="' + id + '"] .ui-mark'));

test("Messages: after an Apply that puts a step first, a message of the run before it names no step of the new list", async (t) => {
  const p = program({ Steps: [hasText, longEnough] });
  p.records = [record(2, 1)];
  const page = await openPage(p, "messages", "?msg=m2");
  t.after(page.close);
  assert.deepEqual(names(page), ["Has text -> /pipeline?step=s1", "Text length at least 20 -> /pipeline?step=s2"]);
  assert.match(mark(page, "m2"), /at step 2/);
  p.writeDraft((f) => f.Steps.unshift(near));
  p.runDraft();
  await until(() => /Filter conditions/.test(names(page).join()), "the names the program gave");
  assert.deepEqual(names(page), ["Filter conditions", "Filter conditions"], "no name and no link of the list that runs now");
  assert.doesNotMatch(mark(page, "m2"), /at step/);
  // A message of the new run is named by the new list.
  p.send("message", { ...record(3, 2, [passed("s1"), passed("s2"), filtered("s3", "MinTextLength")]), outcome: { state: "filtered", stepId: "s3" } });
  await until(() => mark(page, "m3"), "the new message");
  assert.match(mark(page, "m3"), /at step 3, Text length at least 20/);
  assert.deepEqual(page.errors, []);
});
