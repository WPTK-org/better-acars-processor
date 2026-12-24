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

// ---------- Pipeline: what is typed and not in the draft ----------

const running = { run: "2026-12-23T12:30:00Z" };
/** The job the program answers an Apply with. */
const started = () => ({ status: 202, body: { apply: { id: "j90", kind: "apply", state: "running", stage: 1, stages: ["a", "b", "c", "d"], lines: [], changes: 1, startedAt: running.run, stageStartedAt: running.run } } });
const applied = (p) => p.requests.filter((r) => r.path === "/api/apply").map((r) => r.body.rev);
const invalid = (page, key) => page.box(key).getAttribute("aria-invalid") === "true";
const press = async (page, text, root) => {
  page.button(text, root).click();
  await settled();
};

test("Pipeline: Apply waits for what is typed, and stops when another tab changed the draft meanwhile", async (t) => {
  const p = program({ Steps: [longEnough] });
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  type(page.box("MinTextLength"), "44");
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 9), true); // the other tab; its event is not here yet
  p.next("/api/apply", started);
  await press(page, "Apply draft");
  assert.deepEqual(applied(p), [], "nobody has seen the draft that is there now");
  assert.match(flat(page.barEl), /Step 1, Text at least \(characters\): Not saved yet/);
  assert.equal(page.box("MinTextLength").value, "44");
  await press(page, "Apply again");
  assert.deepEqual(p.ops(), ["MinTextLength=44", "MinTextLength=44"]);
  p.next("/api/apply", started);
  await press(page, "Apply draft");
  assert.deepEqual(applied(p), [p.draft.rev]);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: Apply is off while a new address waits for its secret, and the bar leads to the box", async (t) => {
  const p = program({ Steps: [longEnough, { Send: { Matrix: { Homeserver: "https://one.example.test", RoomID: "!room:example.test", AccessToken: "made-up" } } }] });
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "pipeline", "?step=s2");
  t.after(page.close);
  type(page.box("Homeserver"), "https://two.example.test");
  await settled();
  assert.match(flat(page.barEl), /Needs a value/);
  assert.equal(page.button("Apply draft", page.barEl).disabled, true);
  const link = page.barEl.querySelectorAll("a, button").find((x) => /Needs a value/.test(x.textContent));
  link.click();
  await settled();
  assert.equal(page.document.activeElement, page.box("AccessToken"));
  type(page.box("AccessToken"), "made-up-2");
  page.leave();
  await settled();
  assert.deepEqual(p.ops().map((x) => x.replace(/=.*?(,|$)/g, "$1")), ["Homeserver, AccessToken"]);
  assert.equal(page.button("Apply draft", page.barEl).disabled, false);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: an address that waits for its secret is not saved, nor the secret, after another tab's Apply", async (t) => {
  const p = program({ Steps: [{ Send: { Matrix: { Homeserver: "https://one.example.test", RoomID: "!room:example.test", AccessToken: "made-up" } } }] });
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  type(page.box("Homeserver"), "https://two.example.test");
  await settled();
  p.writeDraft((f) => (f.Steps[0].Send.Matrix.RoomID = "!other:example.test"));
  p.runDraft();
  await settled();
  const box = page.box("AccessToken");
  if (!box.hidden) type(box, "made-up-2");
  page.leave();
  await settled();
  assert.deepEqual(p.ops(), []);
  assert.match(flat(page.content.querySelector(".p-notes")), /was not saved: .*in step 1/);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a value that is not valid is in its box again when the person comes back to the step", async (t) => {
  const p = program({ Steps: [longEnough, hasText] });
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  type(page.box("MinTextLength"), "12a");
  page.leave();
  const row = (id) => page.content.querySelector('.p-list [data-step="' + id + '"]');
  row("s2").click();
  await settled();
  row("s1").click();
  await settled();
  assert.equal(page.box("MinTextLength").value, "12a");
  assert.ok(invalid(page, "MinTextLength"));
  type(page.box("MinTextLength"), "12");
  page.leave();
  await settled();
  assert.deepEqual(p.ops(), ["MinTextLength=12"]);
  assert.ok(!invalid(page, "MinTextLength"));
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a value the program refused stays in its box with the program's words, and Apply waits until it is changed", async (t) => {
  const p = program({ Steps: [longEnough, hasText] });
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  p.next("/api/draft/ops", () => ({ status: 422, body: { error: "op", index: 0, message: "Made up: too large." } }));
  type(page.box("MinTextLength"), "99999");
  page.leave();
  await settled();
  assert.match(flat(page.barEl), /Text at least \(characters\): Made up: too large\./);
  p.send("draft", { draft: { ...p.draftView(), rev: "d9" } }); // the editor is drawn again
  await settled();
  assert.equal(page.box("MinTextLength").value, "99999");
  assert.ok(invalid(page, "MinTextLength"));
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a step's YAML with an error keeps its text; the bar leads to it, and the saved text takes the error away", async (t) => {
  const p = program({ Steps: [longEnough, hasText] });
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  const mode = async (value) => {
    const radio = page.content.querySelector('input[type="radio"][value="' + value + '"]');
    radio.checked = true;
    radio.dispatchEvent(new Event("change", { bubbles: true }));
    await settled();
  };
  const area = () => page.content.querySelector(".ui-yaml textarea");
  await mode("yaml");
  const saved = area().value;
  p.next("/api/draft/ops", () => ({ status: 422, body: { error: "yaml", index: 0, line: 5, message: "Made up: bad indent." } }));
  type(area(), "a: [\nmy thirty lines");
  page.leave();
  await settled();
  assert.equal(area().value, "a: [\nmy thirty lines");
  assert.match(flat(page.content.querySelector(".ui-yaml .field-error")), /Line 5: Made up: bad indent\./);
  assert.match(flat(page.barEl), /Step 1, Step YAML: Line 5/);
  await mode("form");
  assert.equal(area(), null);
  page.barEl.querySelector("a.ui-problem-link").click();
  await settled();
  assert.equal(page.document.activeElement, area());
  type(area(), saved);
  page.leave();
  await settled();
  assert.equal(page.content.querySelector(".ui-yaml .field-error"), null);
  assert.equal(page.button("Apply draft", page.barEl).disabled, false);
  assert.equal(p.ops().length, 1, "the saved text is not a change");
  assert.deepEqual(page.errors, []);
});

// ---------- Settings ----------

const place = { ACARSProcessorSettings: { Timezone: "UTC", LLM: { MaxConcurrentCalls: 2 } }, Steps: [longEnough] };

test("Settings: Apply right after typing saves what was typed first, and blames no other tab", async (t) => {
  const p = program(place);
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "settings");
  t.after(page.close);
  type(page.box("MaxConcurrentCalls"), "3");
  p.next("/api/apply", started);
  await press(page, "Apply draft");
  assert.deepEqual(p.ops(), ["MaxConcurrentCalls=3"]);
  assert.deepEqual(applied(p), [p.draft.rev]);
  assert.doesNotMatch(flat(page.barEl), /another tab/);
  assert.deepEqual(page.errors, []);
});

test("Settings: a value that is not valid is listed by the bar, which leads to its box, and holds Apply back", async (t) => {
  const p = program(place);
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "settings");
  t.after(page.close);
  type(page.box("MaxConcurrentCalls"), "3x");
  page.leave();
  await settled();
  assert.equal(page.button("Apply draft", page.barEl).disabled, true);
  page.barEl.querySelector("a.ui-problem-link").click();
  assert.equal(page.document.activeElement, page.box("MaxConcurrentCalls"));
  type(page.box("MaxConcurrentCalls"), "3");
  page.leave();
  await settled();
  assert.equal(page.button("Apply draft", page.barEl).disabled, false);
  assert.deepEqual(page.errors, []);
});

test("Settings: a job that ends while the page writes does not leave it on an old revision", async (t) => {
  const p = program(place);
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "settings");
  t.after(page.close);
  let answer;
  p.next("/api/draft/ops", () => new Promise((r) => (answer = r)));
  type(page.box("MaxConcurrentCalls"), "3");
  page.leave();
  await until(() => answer, "the write on its way");
  p.runDraft(); // a phone applied the draft
  await settled();
  answer({ status: 409, body: { error: "rev", draft: null } });
  await settled();
  type(page.box("MaxConcurrentCalls"), "4");
  page.leave();
  await settled();
  assert.equal(p.draft && p.draft.file.ACARSProcessorSettings.LLM.MaxConcurrentCalls, 4);
  assert.doesNotMatch(flat(page.content.querySelector(".p-notes")), /another tab/);
  assert.deepEqual(page.errors, []);
});
